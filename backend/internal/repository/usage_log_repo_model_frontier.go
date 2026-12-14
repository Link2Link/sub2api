package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// 编译期保证：ModelFrontierService 通过类型断言使用这两个方法，签名漂移会在此处报错而不是运行时降级。
var _ service.ModelFrontierStatsRepository = (*usageLogRepository)(nil)

// modelFrontierEffortExpr 归一化转发给上游的推理强度：小写、去空白，NULL 与空串统一为空字符串。
func modelFrontierEffortExpr(alias string) string {
	column := "reasoning_effort"
	if alias != "" {
		column = alias + "." + column
	}
	return fmt.Sprintf("COALESCE(LOWER(NULLIF(TRIM(%s), '')), '')", column)
}

// modelFrontierTextTokenFilter 只保留按 token 计费的文本请求：
// 排除按次/按图/视频计费与图片输出，避免非 token 计费行扭曲"每百万 token 成本"。
// billing_mode 语义与 appendUsageLogBillingModeWhereConditionWithAlias(token) 一致：
// 历史行 billing_mode 为空且无图片时视为 token 计费。
const modelFrontierTextTokenFilter = `(billing_mode = 'token' OR ((billing_mode IS NULL OR billing_mode = '') AND COALESCE(image_count, 0) <= 0))
	AND image_output_tokens = 0
	AND COALESCE(video_count, 0) = 0
	AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0`

// GetModelFrontierCostStats 返回全站（不区分用户）按 (请求模型, 推理强度) 分桶的成本与活跃度聚合。
// 计费口径：仅 actual_cost > 0 的行参与 billed_* 与 actual_cost 求和（用户侧实际付费）。
// 遗忘口径：同时返回最近调用时间 last_used_at 与按半衰期衰减后的有效请求量 decayed_requests。
func (r *usageLogRepository) GetModelFrontierCostStats(ctx context.Context, startTime, endTime time.Time) (results []usagestats.ModelFrontierCostStat, err error) {
	modelExpr := resolveModelDimensionExpression(usagestats.ModelSourceRequested)
	effortExpr := modelFrontierEffortExpr("")
	halfLifeSeconds := service.ModelFrontierDecayHalfLife.Seconds()
	query := fmt.Sprintf(`
		SELECT
			%s AS model,
			%s AS effort,
			COUNT(*) AS requests,
			COUNT(*) FILTER (WHERE actual_cost > 0) AS billed_requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) FILTER (WHERE actual_cost > 0), 0) AS billed_tokens,
			COALESCE(SUM(actual_cost) FILTER (WHERE actual_cost > 0), 0) AS actual_cost,
			ARRAY_AGG(DISTINCT group_id) FILTER (WHERE group_id IS NOT NULL) AS group_ids,
			MAX(created_at) AS last_used_at,
			COALESCE(SUM(POWER(0.5::double precision, GREATEST(EXTRACT(EPOCH FROM ($2::timestamptz - created_at))::double precision, 0.0) / $3::double precision)), 0) AS decayed_requests
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
			AND %s
		GROUP BY 1, 2
		ORDER BY requests DESC
	`, modelExpr, effortExpr, modelFrontierTextTokenFilter)

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, halfLifeSeconds)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]usagestats.ModelFrontierCostStat, 0)
	for rows.Next() {
		var row usagestats.ModelFrontierCostStat
		var lastUsedAt sql.NullTime
		if err := rows.Scan(
			&row.Model,
			&row.ReasoningEffort,
			&row.Requests,
			&row.BilledRequests,
			&row.BilledTokens,
			&row.ActualCost,
			pq.Array(&row.GroupIDs),
			&lastUsedAt,
			&row.DecayedRequests,
		); err != nil {
			return nil, err
		}
		if lastUsedAt.Valid {
			t := lastUsedAt.Time.UTC()
			row.LastUsedAt = &t
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// GetModelFrontierRecentTPS 对每个 (请求模型, 推理强度) 取窗口内最近 limit 条有效 TPS 样本求平均。
// TPS 口径与 usageLogOutputTPSFilterExpr 一致（端到端输出 token / 总耗时）。
// 每个桶走 LATERAL + LIMIT，命中 idx_usage_logs_effective_requested_model_created
// (有效请求模型, created_at DESC) 索引倒序扫描，热门模型只读几十行即可。
func (r *usageLogRepository) GetModelFrontierRecentTPS(ctx context.Context, startTime, endTime time.Time, keys []usagestats.ModelEffortKey, limit int) (results []usagestats.ModelFrontierTPSStat, err error) {
	if len(keys) == 0 || limit <= 0 {
		return []usagestats.ModelFrontierTPSStat{}, nil
	}
	models := make([]string, 0, len(keys))
	efforts := make([]string, 0, len(keys))
	for _, key := range keys {
		models = append(models, key.Model)
		efforts = append(efforts, key.ReasoningEffort)
	}

	modelExpr := resolveModelDimensionExpressionWithAlias(usagestats.ModelSourceRequested, "ul")
	effortExpr := modelFrontierEffortExpr("ul")
	query := fmt.Sprintf(`
		SELECT p.model, p.effort, COALESCE(r.samples, 0) AS samples, r.avg_tps
		FROM unnest($3::text[], $4::text[]) AS p(model, effort)
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS samples, AVG(s.tps) AS avg_tps
			FROM (
				SELECT ul.output_tokens * 1000.0 / ul.duration_ms AS tps
				FROM usage_logs ul
				WHERE %s = p.model
					AND %s = p.effort
					AND ul.created_at >= $1 AND ul.created_at < $2
					AND %s
				ORDER BY ul.created_at DESC
				LIMIT $5
			) s
		) r ON TRUE
	`, modelExpr, effortExpr, usageLogOutputTPSFilterExpr())

	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime, pq.Array(models), pq.Array(efforts), limit)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]usagestats.ModelFrontierTPSStat, 0, len(keys))
	for rows.Next() {
		var row usagestats.ModelFrontierTPSStat
		var avgTPS sql.NullFloat64
		if err := rows.Scan(&row.Model, &row.ReasoningEffort, &row.SampleCount, &avgTPS); err != nil {
			return nil, err
		}
		row.AvgOutputTPS = nullableFloat64Ptr(avgTPS)
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}
