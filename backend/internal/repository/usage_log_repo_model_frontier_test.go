package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestUsageLogRepositoryGetModelFrontierCostStats(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(7 * 24 * time.Hour)
	last1 := end.Add(-2 * time.Hour)
	last2 := end.Add(-5 * 24 * time.Hour)

	// 全站口径：不带 user_id 过滤；只统计 token 计费文本请求；按 (有效请求模型, 归一推理强度) 分桶；
	// 计费口径只累计 actual_cost > 0 的行；同时返回最近调用时间与指数衰减有效请求数。
	mock.ExpectQuery(`(?s)SELECT\s+COALESCE\(NULLIF\(TRIM\(requested_model\), ''\), model\) AS model,\s+`+
		`COALESCE\(LOWER\(NULLIF\(TRIM\(reasoning_effort\), ''\)\), ''\) AS effort,.*`+
		`COUNT\(\*\) FILTER \(WHERE actual_cost > 0\) AS billed_requests,.*`+
		`SUM\(actual_cost\) FILTER \(WHERE actual_cost > 0\).*`+
		`MAX\(created_at\) AS last_used_at,.*`+
		`POWER\(0\.5::double precision,.*\$2::timestamptz - created_at.*\$3::double precision.*AS decayed_requests.*`+
		`WHERE created_at >= \$1 AND created_at < \$2\s+AND \(billing_mode = 'token'.*`+
		`AND image_output_tokens = 0\s+AND COALESCE\(video_count, 0\) = 0.*GROUP BY 1, 2`).
		WithArgs(start, end, service.ModelFrontierDecayHalfLife.Seconds()).
		WillReturnRows(sqlmock.NewRows([]string{"model", "effort", "requests", "billed_requests", "billed_tokens", "actual_cost", "group_ids", "last_used_at", "decayed_requests"}).
			AddRow("gpt-5", "high", int64(60), int64(55), int64(3_000_000), 4.5, "{1,2}", last1, 48.5).
			AddRow("claude-opus-4-5", "", int64(12), int64(10), int64(100_000), 0.2, nil, last2, 3.8))

	stats, err := repo.GetModelFrontierCostStats(context.Background(), start, end)
	require.NoError(t, err)
	require.Equal(t, []usagestats.ModelFrontierCostStat{
		{ModelEffortKey: usagestats.ModelEffortKey{Model: "gpt-5", ReasoningEffort: "high"}, Requests: 60, BilledRequests: 55, BilledTokens: 3_000_000, ActualCost: 4.5, GroupIDs: []int64{1, 2}, LastUsedAt: &last1, DecayedRequests: 48.5},
		{ModelEffortKey: usagestats.ModelEffortKey{Model: "claude-opus-4-5", ReasoningEffort: ""}, Requests: 12, BilledRequests: 10, BilledTokens: 100_000, ActualCost: 0.2, LastUsedAt: &last2, DecayedRequests: 3.8},
	}, stats)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryGetModelFrontierRecentTPS(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	keys := []usagestats.ModelEffortKey{{Model: "gpt-5", ReasoningEffort: "high"}, {Model: "claude-opus-4-5", ReasoningEffort: ""}}

	// 每个桶 LATERAL 倒序取最近 N 条有效 TPS 样本；模型表达式必须与
	// idx_usage_logs_effective_requested_model_created 的索引表达式一致才能走索引。
	mock.ExpectQuery(`(?s)FROM unnest\(\$3::text\[\], \$4::text\[\]\) AS p\(model, effort\)\s+LEFT JOIN LATERAL.*`+
		`WHERE COALESCE\(NULLIF\(TRIM\(ul\.requested_model\), ''\), ul\.model\) = p\.model\s+`+
		`AND COALESCE\(LOWER\(NULLIF\(TRIM\(ul\.reasoning_effort\), ''\)\), ''\) = p\.effort.*`+
		`output_tokens > 0 AND duration_ms > 0.*ORDER BY ul\.created_at DESC\s+LIMIT \$5`).
		WithArgs(start, end, pq.Array([]string{"gpt-5", "claude-opus-4-5"}), pq.Array([]string{"high", ""}), 50).
		WillReturnRows(sqlmock.NewRows([]string{"model", "effort", "samples", "avg_tps"}).
			AddRow("gpt-5", "high", int64(50), 61.5).
			AddRow("claude-opus-4-5", "", int64(0), nil))

	stats, err := repo.GetModelFrontierRecentTPS(context.Background(), start, end, keys, 50)
	require.NoError(t, err)
	require.Len(t, stats, 2)
	require.Equal(t, int64(50), stats[0].SampleCount)
	require.NotNil(t, stats[0].AvgOutputTPS)
	require.InDelta(t, 61.5, *stats[0].AvgOutputTPS, 1e-9)
	require.Nil(t, stats[1].AvgOutputTPS)
	require.NoError(t, mock.ExpectationsWereMet())

	empty, err := repo.GetModelFrontierRecentTPS(context.Background(), start, end, nil, 50)
	require.NoError(t, err)
	require.Empty(t, empty)
}
