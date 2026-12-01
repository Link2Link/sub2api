package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// usageRefundModelExpr 与用量页「请求模型」维度一致（见 resolveModelDimensionExpression）。
const usageRefundModelExpr = "COALESCE(NULLIF(TRIM(ul.requested_model), ''), ul.model)"

// usageRefundEligibleWhere 余额计费且有实际扣费的用量记录（$1 user_id, $2 start, $3 end）。
// billing_type = 0 为余额计费；actual_cost = 0 的行（免费、扣费失败）没有扣余额，不可返还。
const usageRefundEligibleWhere = `
	ul.user_id = $1
	AND ul.created_at >= $2 AND ul.created_at < $3
	AND ul.billing_type = 0
	AND ul.actual_cost > 0`

type usageRefundRepository struct {
	db *sql.DB
}

// NewUsageRefundRepository 创建用量返还仓储（纯 SQL，自管事务）。
func NewUsageRefundRepository(sqlDB *sql.DB) service.UsageRefundRepository {
	return &usageRefundRepository{db: sqlDB}
}

func (r *usageRefundRepository) ListBreakdown(ctx context.Context, userID int64, start, end time.Time, limit int) (_ []service.UsageRefundBreakdownItem, _ bool, err error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("usage refund repository db is nil")
	}
	if limit <= 0 {
		limit = 500
	}
	// 每条消耗按 ROUND(actual_cost, 8) 计——与扣费时 QuantizeUsageBillingAmount 的精度一致。
	query := `
		SELECT group_id, group_name, model,
		       refundable_count, refundable_amount::text,
		       refunded_count, refunded_amount::text
		FROM (
			SELECT
				COALESCE(ul.group_id, 0) AS group_id,
				COALESCE(MAX(g.name), '') AS group_name,
				` + usageRefundModelExpr + ` AS model,
				COUNT(*) FILTER (WHERE ri.usage_log_id IS NULL) AS refundable_count,
				COALESCE(SUM(ROUND(ul.actual_cost, 8)) FILTER (WHERE ri.usage_log_id IS NULL), 0) AS refundable_amount,
				COUNT(*) FILTER (WHERE ri.usage_log_id IS NOT NULL) AS refunded_count,
				COALESCE(SUM(ROUND(ul.actual_cost, 8)) FILTER (WHERE ri.usage_log_id IS NOT NULL), 0) AS refunded_amount
			FROM usage_logs ul
			LEFT JOIN usage_refund_items ri ON ri.usage_log_id = ul.id
			LEFT JOIN groups g ON g.id = ul.group_id
			WHERE ` + usageRefundEligibleWhere + `
			GROUP BY COALESCE(ul.group_id, 0), ` + usageRefundModelExpr + `
		) t
		ORDER BY refundable_amount DESC, refunded_amount DESC, group_id, model
		LIMIT $4`

	rows, err := r.db.QueryContext(ctx, query, userID, start, end, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	items := make([]service.UsageRefundBreakdownItem, 0)
	for rows.Next() {
		var (
			item                             service.UsageRefundBreakdownItem
			refundableAmount, refundedAmount string
		)
		if err := rows.Scan(
			&item.GroupID,
			&item.GroupName,
			&item.Model,
			&item.RefundableCount,
			&refundableAmount,
			&item.RefundedCount,
			&refundedAmount,
		); err != nil {
			return nil, false, err
		}
		if item.RefundableAmount, err = parseNumericText(refundableAmount); err != nil {
			return nil, false, err
		}
		if item.RefundedAmount, err = parseNumericText(refundedAmount); err != nil {
			return nil, false, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return items, truncated, nil
}

func (r *usageRefundRepository) ListRecentByUser(ctx context.Context, userID int64, limit int) (_ []service.UsageRefund, err error) {
	if r == nil || r.db == nil {
		return nil, errors.New("usage refund repository db is nil")
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, user_id, period_days, range_start, range_end, group_ids, models, ratio_percent,
		       request_count, consumed_amount::text, refund_amount::text,
		       balance_before::text, balance_after::text, redeem_code_id, operator_user_id, notes, created_at
		FROM usage_refunds
		WHERE user_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	out := make([]service.UsageRefund, 0)
	for rows.Next() {
		refund, err := scanUsageRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *refund)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Apply 在单个事务内完成一次返还：
//  1. 插入返还单（金额占位 0）；
//  2. INSERT ... SELECT ... ON CONFLICT (usage_log_id) DO NOTHING 认领待返还记录并汇总——
//     主键保证每条消耗最多返还一次，并发返还时后者等待前者提交后跳过已认领行；
//     按 ul.id 顺序插入，使并发事务以相同顺序加锁，避免互相死锁；
//  3. 回写条数、消耗与返还金额（numeric 全程计算，不经 float）；
//  4. 加余额：不要求结果非负（透支用户同样可返还），不累计 total_recharged；
//  5. 写余额流水 redeem_codes(type=usage_refund)，并回写到返还单。
//
// 用户行锁只在第 4 步获取，持有到提交，不阻塞该用户的计费过久。
func (r *usageRefundRepository) Apply(ctx context.Context, cmd *service.UsageRefundCommand) (_ *service.UsageRefund, err error) {
	if cmd == nil {
		return nil, service.ErrUsageRefundNothingToRefund
	}
	if r == nil || r.db == nil {
		return nil, errors.New("usage refund repository db is nil")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	groupIDs := cmd.GroupIDs
	if groupIDs == nil {
		groupIDs = []int64{}
	}
	models := cmd.Models
	if models == nil {
		models = []string{}
	}
	var operator sql.NullInt64
	if cmd.OperatorUserID != nil {
		operator = sql.NullInt64{Int64: *cmd.OperatorUserID, Valid: true}
	}

	var (
		refundID  int64
		createdAt time.Time
	)
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO usage_refunds (user_id, period_days, range_start, range_end, group_ids, models, ratio_percent, operator_user_id, notes)
		VALUES ($1, $2, $3, $4, $5::bigint[], $6::text[], $7, $8, $9)
		RETURNING id, created_at`,
		cmd.UserID, cmd.PeriodDays, cmd.RangeStart, cmd.RangeEnd,
		pq.Array(groupIDs), pq.Array(models), cmd.RatioPercent, operator, cmd.Notes,
	).Scan(&refundID, &createdAt); err != nil {
		return nil, fmt.Errorf("insert usage refund: %w", err)
	}

	var (
		requestCount int64
		consumedText string
	)
	if err := tx.QueryRowContext(ctx, `
		WITH claimed AS (
			INSERT INTO usage_refund_items (usage_log_id, refund_id, user_id, actual_cost)
			SELECT ul.id, $6::bigint, ul.user_id, ROUND(ul.actual_cost, 8)
			FROM usage_logs ul
			WHERE `+usageRefundEligibleWhere+`
			  AND (cardinality($4::bigint[]) = 0 OR COALESCE(ul.group_id, 0) = ANY($4::bigint[]))
			  AND (cardinality($5::text[]) = 0 OR `+usageRefundModelExpr+` = ANY($5::text[]))
			  AND NOT EXISTS (SELECT 1 FROM usage_refund_items ri WHERE ri.usage_log_id = ul.id)
			ORDER BY ul.id
			ON CONFLICT (usage_log_id) DO NOTHING
			RETURNING actual_cost
		)
		SELECT COUNT(*), COALESCE(SUM(actual_cost), 0)::text FROM claimed`,
		cmd.UserID, cmd.RangeStart, cmd.RangeEnd, pq.Array(groupIDs), pq.Array(models), refundID,
	).Scan(&requestCount, &consumedText); err != nil {
		return nil, fmt.Errorf("claim usage refund items: %w", err)
	}
	if requestCount == 0 {
		return nil, service.ErrUsageRefundNothingToRefund
	}

	var refundText string
	if err := tx.QueryRowContext(ctx, `
		UPDATE usage_refunds
		SET request_count = $2,
		    consumed_amount = $3::numeric,
		    refund_amount = ROUND($3::numeric * ratio_percent / 100, 8)
		WHERE id = $1
		RETURNING refund_amount::text`,
		refundID, requestCount, consumedText,
	).Scan(&refundText); err != nil {
		return nil, fmt.Errorf("update usage refund amount: %w", err)
	}
	refundDecimal, err := decimal.NewFromString(refundText)
	if err != nil {
		return nil, fmt.Errorf("parse usage refund amount %q: %w", refundText, err)
	}
	if !refundDecimal.IsPositive() {
		return nil, service.ErrUsageRefundNothingToRefund
	}

	var balanceBeforeText, balanceAfterText string
	err = tx.QueryRowContext(ctx, `
		UPDATE users
		SET balance = balance + $1::numeric, updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING (balance - $1::numeric)::text, balance::text`,
		refundText, cmd.UserID,
	).Scan(&balanceBeforeText, &balanceAfterText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("credit user balance: %w", err)
	}

	var redeemCodeID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO redeem_codes (code, type, value, status, used_by, used_at, notes, created_at)
		VALUES ($1, $2, $3::numeric, $4, $5, NOW(), NULLIF($6, ''), NOW())
		RETURNING id`,
		cmd.RedeemCode, service.AdjustmentTypeUsageRefund, refundText, service.StatusUsed, cmd.UserID, cmd.Notes,
	).Scan(&redeemCodeID); err != nil {
		return nil, fmt.Errorf("insert usage refund ledger: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE usage_refunds
		SET redeem_code_id = $2, balance_before = $3::numeric, balance_after = $4::numeric
		WHERE id = $1`,
		refundID, redeemCodeID, balanceBeforeText, balanceAfterText,
	); err != nil {
		return nil, fmt.Errorf("link usage refund ledger: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	tx = nil

	consumed, err := parseNumericText(consumedText)
	if err != nil {
		return nil, err
	}
	refundAmount, _ := refundDecimal.Float64()
	balanceBefore, err := parseNumericText(balanceBeforeText)
	if err != nil {
		return nil, err
	}
	balanceAfter, err := parseNumericText(balanceAfterText)
	if err != nil {
		return nil, err
	}

	return &service.UsageRefund{
		ID:             refundID,
		UserID:         cmd.UserID,
		PeriodDays:     cmd.PeriodDays,
		RangeStart:     cmd.RangeStart,
		RangeEnd:       cmd.RangeEnd,
		GroupIDs:       append([]int64(nil), groupIDs...),
		Models:         append([]string(nil), models...),
		RatioPercent:   cmd.RatioPercent,
		RequestCount:   requestCount,
		ConsumedAmount: consumed,
		RefundAmount:   refundAmount,
		BalanceBefore:  &balanceBefore,
		BalanceAfter:   &balanceAfter,
		RedeemCodeID:   &redeemCodeID,
		OperatorUserID: cmd.OperatorUserID,
		Notes:          cmd.Notes,
		CreatedAt:      createdAt,
	}, nil
}

type usageRefundScanner interface {
	Scan(dest ...any) error
}

func scanUsageRefund(row usageRefundScanner) (*service.UsageRefund, error) {
	var (
		refund                              service.UsageRefund
		groupIDs                            pq.Int64Array
		models                              pq.StringArray
		consumedText, refundText            string
		balanceBeforeText, balanceAfterText sql.NullString
		redeemCodeID, operatorUserID        sql.NullInt64
		periodDays, ratioPercent            int64
	)
	if err := row.Scan(
		&refund.ID,
		&refund.UserID,
		&periodDays,
		&refund.RangeStart,
		&refund.RangeEnd,
		&groupIDs,
		&models,
		&ratioPercent,
		&refund.RequestCount,
		&consumedText,
		&refundText,
		&balanceBeforeText,
		&balanceAfterText,
		&redeemCodeID,
		&operatorUserID,
		&refund.Notes,
		&refund.CreatedAt,
	); err != nil {
		return nil, err
	}
	refund.PeriodDays = int(periodDays)
	refund.RatioPercent = int(ratioPercent)
	refund.GroupIDs = []int64(groupIDs)
	if refund.GroupIDs == nil {
		refund.GroupIDs = []int64{}
	}
	refund.Models = []string(models)
	if refund.Models == nil {
		refund.Models = []string{}
	}
	var err error
	if refund.ConsumedAmount, err = parseNumericText(consumedText); err != nil {
		return nil, err
	}
	if refund.RefundAmount, err = parseNumericText(refundText); err != nil {
		return nil, err
	}
	if refund.BalanceBefore, err = parseNullableNumericText(balanceBeforeText); err != nil {
		return nil, err
	}
	if refund.BalanceAfter, err = parseNullableNumericText(balanceAfterText); err != nil {
		return nil, err
	}
	if redeemCodeID.Valid {
		id := redeemCodeID.Int64
		refund.RedeemCodeID = &id
	}
	if operatorUserID.Valid {
		id := operatorUserID.Int64
		refund.OperatorUserID = &id
	}
	return &refund, nil
}

func parseNumericText(text string) (float64, error) {
	if text == "" {
		return 0, nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("parse numeric %q: %w", text, err)
	}
	return value, nil
}

func parseNullableNumericText(text sql.NullString) (*float64, error) {
	if !text.Valid {
		return nil, nil
	}
	value, err := parseNumericText(text.String)
	if err != nil {
		return nil, err
	}
	return &value, nil
}
