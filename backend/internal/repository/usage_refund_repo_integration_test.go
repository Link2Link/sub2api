//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type usageRefundFixture struct {
	userID    int64
	apiKeyID  int64
	accountID int64
	groupA    int64
	groupB    int64
}

func newUsageRefundFixture(t *testing.T, balance float64) usageRefundFixture {
	t.Helper()
	client := testEntClient(t)
	suffix := uuid.NewString()
	user := mustCreateUser(t, client, &service.User{
		Email:   fmt.Sprintf("usage-refund-%s@example.com", suffix),
		Balance: balance,
	})
	groupA := mustCreateGroup(t, client, &service.Group{Name: "usage-refund-a-" + suffix, RateMultiplier: 1})
	groupB := mustCreateGroup(t, client, &service.Group{Name: "usage-refund-b-" + suffix, RateMultiplier: 1})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-usage-refund-" + suffix, Name: "refund"})
	account := mustCreateAccount(t, client, &service.Account{Name: "usage-refund-account-" + suffix, Type: service.AccountTypeAPIKey})
	return usageRefundFixture{userID: user.ID, apiKeyID: apiKey.ID, accountID: account.ID, groupA: groupA.ID, groupB: groupB.ID}
}

type usageRefundLogSpec struct {
	groupID        *int64
	model          string
	requestedModel string
	actualCost     string // numeric literal, keeps full decimal(20,10) precision
	billingType    int
	createdAt      time.Time
}

func (f usageRefundFixture) insertLog(t *testing.T, spec usageRefundLogSpec) int64 {
	t.Helper()
	var requested sql.NullString
	if spec.requestedModel != "" {
		requested = sql.NullString{String: spec.requestedModel, Valid: true}
	}
	var groupID sql.NullInt64
	if spec.groupID != nil {
		groupID = sql.NullInt64{Int64: *spec.groupID, Valid: true}
	}
	var id int64
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), `
		INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, group_id, actual_cost, total_cost, billing_type, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $8::numeric, $9, $10)
		RETURNING id`,
		f.userID, f.apiKeyID, f.accountID, "refund-"+uuid.NewString(), spec.model, requested, groupID, spec.actualCost, spec.billingType, spec.createdAt,
	).Scan(&id))
	return id
}

func (f usageRefundFixture) balance(t *testing.T) float64 {
	t.Helper()
	var balance float64
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), "SELECT balance FROM users WHERE id = $1", f.userID).Scan(&balance))
	return balance
}

func (f usageRefundFixture) countRows(t *testing.T, query string) int {
	t.Helper()
	var n int
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), query, f.userID).Scan(&n))
	return n
}

func usageRefundCommand(f usageRefundFixture, start, end time.Time, groupIDs []int64, models []string, ratio int) *service.UsageRefundCommand {
	operator := int64(1)
	return &service.UsageRefundCommand{
		UserID:         f.userID,
		PeriodDays:     3,
		RangeStart:     start,
		RangeEnd:       end,
		GroupIDs:       groupIDs,
		Models:         models,
		RatioPercent:   ratio,
		Notes:          "upstream outage",
		OperatorUserID: &operator,
		RedeemCode:     uuid.NewString()[:32],
	}
}

func TestUsageRefundRepository_PreviewAndApply(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageRefundRepository(integrationDB)
	f := newUsageRefundFixture(t, 10)

	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-48 * time.Hour)
	in := end.Add(-time.Hour)

	// 分组 A / sonnet：两条余额计费
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "claude-sonnet-upstream", requestedModel: "claude-sonnet", actualCost: "1.25", createdAt: in})
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "claude-sonnet-upstream", requestedModel: "claude-sonnet", actualCost: "0.0000781250", createdAt: in})
	// 分组 B / opus（requested_model 为空时回退 model）
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupB, model: "claude-opus", actualCost: "2", createdAt: in})
	// 无分组的历史 Key
	f.insertLog(t, usageRefundLogSpec{model: "legacy-model", actualCost: "0.5", createdAt: in})
	// 不可返还：订阅计费、零费用、时段外
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "claude-sonnet", actualCost: "9", billingType: 1, createdAt: in})
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "claude-sonnet", actualCost: "0", createdAt: in})
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "claude-sonnet", actualCost: "7", createdAt: start.Add(-time.Second)})

	items, truncated, err := repo.ListBreakdown(ctx, f.userID, start, end, 500)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, items, 3)
	// 按可返还金额降序
	require.Equal(t, f.groupB, items[0].GroupID)
	require.Equal(t, "claude-opus", items[0].Model)
	require.InDelta(t, 2.0, items[0].RefundableAmount, 1e-9)
	require.Equal(t, f.groupA, items[1].GroupID)
	require.Equal(t, "claude-sonnet", items[1].Model)
	require.NotEmpty(t, items[1].GroupName)
	require.Equal(t, int64(2), items[1].RefundableCount)
	// 0.0000781250 按扣费精度 ROUND(·, 8) = 0.00007813
	require.InDelta(t, 1.25007813, items[1].RefundableAmount, 1e-12)
	require.Equal(t, int64(0), items[2].GroupID)
	require.Equal(t, "legacy-model", items[2].Model)

	// 1) 分组 A + 50%
	refund, err := repo.Apply(ctx, usageRefundCommand(f, start, end, []int64{f.groupA}, nil, 50))
	require.NoError(t, err)
	require.Equal(t, int64(2), refund.RequestCount)
	require.InDelta(t, 1.25007813, refund.ConsumedAmount, 1e-12)
	require.InDelta(t, 0.62503907, refund.RefundAmount, 1e-12) // ROUND(1.25007813 * 50 / 100, 8)
	require.NotNil(t, refund.BalanceBefore)
	require.NotNil(t, refund.BalanceAfter)
	require.InDelta(t, 10, *refund.BalanceBefore, 1e-9)
	require.InDelta(t, 10.62503907, *refund.BalanceAfter, 1e-9)
	require.InDelta(t, 10.62503907, f.balance(t), 1e-9)
	require.NotNil(t, refund.RedeemCodeID)

	var (
		ledgerType   string
		ledgerValue  float64
		ledgerStatus string
		ledgerNotes  sql.NullString
		usedBy       int64
	)
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT type, value, status, notes, used_by FROM redeem_codes WHERE id = $1", *refund.RedeemCodeID,
	).Scan(&ledgerType, &ledgerValue, &ledgerStatus, &ledgerNotes, &usedBy))
	require.Equal(t, service.AdjustmentTypeUsageRefund, ledgerType)
	require.InDelta(t, 0.62503907, ledgerValue, 1e-12)
	require.Equal(t, service.StatusUsed, ledgerStatus)
	require.Equal(t, "upstream outage", ledgerNotes.String)
	require.Equal(t, f.userID, usedBy)

	// 共享兑换码迁移的触发器把单次使用的流水镜像进 redeem_code_usages（余额流水/兑换记录读这张表）
	var (
		usageType  string
		usageValue float64
	)
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT type, value FROM redeem_code_usages WHERE redeem_code_id = $1 AND user_id = $2", *refund.RedeemCodeID, f.userID,
	).Scan(&usageType, &usageValue))
	require.Equal(t, service.AdjustmentTypeUsageRefund, usageType)
	require.InDelta(t, 0.62503907, usageValue, 1e-12)

	// 返还不算充值
	var totalRecharged float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT total_recharged FROM users WHERE id = $1", f.userID).Scan(&totalRecharged))
	require.Zero(t, totalRecharged)

	// 预览反映已返还
	items, _, err = repo.ListBreakdown(ctx, f.userID, start, end, 500)
	require.NoError(t, err)
	for _, item := range items {
		if item.GroupID == f.groupA {
			require.Zero(t, item.RefundableCount)
			require.Equal(t, int64(2), item.RefundedCount)
			require.InDelta(t, 1.25007813, item.RefundedAmount, 1e-12)
		}
	}

	// 2) 全部 + 100%：已按 50% 返还过的分组 A 记录不再返还
	refund2, err := repo.Apply(ctx, usageRefundCommand(f, start, end, nil, nil, 100))
	require.NoError(t, err)
	require.Equal(t, int64(2), refund2.RequestCount)
	require.InDelta(t, 2.5, refund2.RefundAmount, 1e-12)
	require.InDelta(t, 13.12503907, f.balance(t), 1e-9)

	// 3) 已无可返还：不写入任何数据
	refundsBefore := f.countRows(t, "SELECT COUNT(*) FROM usage_refunds WHERE user_id = $1")
	ledgersBefore := f.countRows(t, "SELECT COUNT(*) FROM redeem_codes WHERE used_by = $1")
	_, err = repo.Apply(ctx, usageRefundCommand(f, start, end, nil, nil, 100))
	require.ErrorIs(t, err, service.ErrUsageRefundNothingToRefund)
	require.Equal(t, refundsBefore, f.countRows(t, "SELECT COUNT(*) FROM usage_refunds WHERE user_id = $1"))
	require.Equal(t, ledgersBefore, f.countRows(t, "SELECT COUNT(*) FROM redeem_codes WHERE used_by = $1"))
	require.Equal(t, 4, f.countRows(t, "SELECT COUNT(*) FROM usage_refund_items WHERE user_id = $1"))

	// 最近返还单：倒序，筛选条件落库
	recent, err := repo.ListRecentByUser(ctx, f.userID, 10)
	require.NoError(t, err)
	require.Len(t, recent, 2)
	require.Equal(t, refund2.ID, recent[0].ID)
	require.Equal(t, []int64{}, recent[0].GroupIDs)
	require.Equal(t, refund.ID, recent[1].ID)
	require.Equal(t, []int64{f.groupA}, recent[1].GroupIDs)
	require.Equal(t, 50, recent[1].RatioPercent)
	require.InDelta(t, 0.62503907, recent[1].RefundAmount, 1e-12)
	require.NotNil(t, recent[1].OperatorUserID)
	require.Equal(t, int64(1), *recent[1].OperatorUserID)
}

func TestUsageRefundRepository_ModelFilterUsesRequestedModel(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageRefundRepository(integrationDB)
	f := newUsageRefundFixture(t, 0)

	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-24 * time.Hour)
	in := end.Add(-time.Minute)
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "upstream-x", requestedModel: "public-x", actualCost: "1", createdAt: in})
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "public-y", actualCost: "3", createdAt: in})

	refund, err := repo.Apply(ctx, usageRefundCommand(f, start, end, nil, []string{"public-x"}, 100))
	require.NoError(t, err)
	require.Equal(t, int64(1), refund.RequestCount)
	require.InDelta(t, 1, refund.RefundAmount, 1e-12)

	_, err = repo.Apply(ctx, usageRefundCommand(f, start, end, nil, []string{"upstream-x"}, 100))
	require.ErrorIs(t, err, service.ErrUsageRefundNothingToRefund)
}

func TestUsageRefundRepository_OverdraftUserCanBeRefunded(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageRefundRepository(integrationDB)
	f := newUsageRefundFixture(t, 0)
	_, err := integrationDB.ExecContext(ctx, "UPDATE users SET balance = -2 WHERE id = $1", f.userID)
	require.NoError(t, err)

	end := time.Now().UTC().Truncate(time.Microsecond)
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "m", actualCost: "3", createdAt: end.Add(-time.Minute)})

	refund, err := repo.Apply(ctx, usageRefundCommand(f, end.Add(-time.Hour), end, nil, nil, 100))
	require.NoError(t, err)
	require.InDelta(t, -2, *refund.BalanceBefore, 1e-9)
	require.InDelta(t, 1, *refund.BalanceAfter, 1e-9)
	require.InDelta(t, 1, f.balance(t), 1e-9)
}

func TestUsageRefundRepository_DeletedUserRollsBack(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageRefundRepository(integrationDB)
	f := newUsageRefundFixture(t, 5)

	end := time.Now().UTC().Truncate(time.Microsecond)
	f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "m", actualCost: "1", createdAt: end.Add(-time.Minute)})
	_, err := integrationDB.ExecContext(ctx, "UPDATE users SET deleted_at = NOW() WHERE id = $1", f.userID)
	require.NoError(t, err)

	_, err = repo.Apply(ctx, usageRefundCommand(f, end.Add(-time.Hour), end, nil, nil, 100))
	require.ErrorIs(t, err, service.ErrUserNotFound)
	require.Zero(t, f.countRows(t, "SELECT COUNT(*) FROM usage_refunds WHERE user_id = $1"))
	require.Zero(t, f.countRows(t, "SELECT COUNT(*) FROM usage_refund_items WHERE user_id = $1"))
}

func TestUsageRefundRepository_ConcurrentApplyRefundsOnce(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageRefundRepository(integrationDB)
	f := newUsageRefundFixture(t, 0)

	end := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < 50; i++ {
		f.insertLog(t, usageRefundLogSpec{groupID: &f.groupA, model: "m", actualCost: "0.1", createdAt: end.Add(-time.Duration(i+1) * time.Second)})
	}

	const workers = 4
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		refunded  float64
		succeeded int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refund, err := repo.Apply(ctx, usageRefundCommand(f, end.Add(-time.Hour), end, nil, nil, 100))
			if err != nil {
				assert.ErrorIs(t, err, service.ErrUsageRefundNothingToRefund)
				return
			}
			mu.Lock()
			refunded += refund.RefundAmount
			succeeded++
			mu.Unlock()
		}()
	}
	wg.Wait()

	require.GreaterOrEqual(t, succeeded, 1)
	require.InDelta(t, 5, refunded, 1e-9)
	require.InDelta(t, 5, f.balance(t), 1e-9)
	require.Equal(t, 50, f.countRows(t, "SELECT COUNT(*) FROM usage_refund_items WHERE user_id = $1"))
}
