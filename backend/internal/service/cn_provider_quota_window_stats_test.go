package service

// QueryWindowStats（滚动窗口本地用量）回归测试：
//   - 窗口起点由账号 extra 的 reset_at 快照反推，缺失/过期时退化为 now - 窗口时长；
//   - 只读本地 usage_logs，不发起任何上游探测；
//   - 平台/模式校验与探测入口一致，非 MiniMax coding 账号拒绝。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type cnWindowStatsLogRepo struct {
	starts []time.Time
	stats  *usagestats.AccountStats
	err    error
}

func (r *cnWindowStatsLogRepo) GetAccountWindowStats(_ context.Context, _ int64, start time.Time) (*usagestats.AccountStats, error) {
	r.starts = append(r.starts, start)
	if r.err != nil {
		return nil, r.err
	}
	return r.stats, nil
}

func minimaxCodingAccountWithExtra(extra map[string]any) *Account {
	return &Account{
		ID: 25, Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{"account_mode": AccountModeCoding, "api_key": "sk-test"},
		Extra:       extra,
	}
}

func newCNWindowStatsService(account *Account, logs *cnWindowStatsLogRepo) *CNProviderQuotaService {
	svc := NewCNProviderQuotaService(&fakeCNProbeAccountRepo{account: account}, nil, &recordingHTTPUpstream{}, nil)
	svc.SetUsageLogRepo(logs)
	return svc
}

func TestCNProviderQuotaService_QueryWindowStats_DerivesWindowStartsFromSnapshot(t *testing.T) {
	now := time.Now().UTC()
	fiveHourReset := now.Add(2 * time.Hour).Format(time.RFC3339)
	weeklyReset := now.Add(48 * time.Hour).Format(time.RFC3339)
	account := minimaxCodingAccountWithExtra(map[string]any{
		"minimax_5h_used_percent":      7.0,
		"minimax_5h_reset_at":          fiveHourReset,
		"minimax_weekly_used_percent":  1.0,
		"minimax_weekly_reset_at":      weeklyReset,
		"minimax_monthly_used_percent": nil,
	})
	logs := &cnWindowStatsLogRepo{stats: &usagestats.AccountStats{Requests: 3, Tokens: 300, Cost: 0.5, StandardCost: 0.4, UserCost: 0.6}}
	svc := newCNWindowStatsService(account, logs)

	windows, err := svc.QueryWindowStats(context.Background(), account.ID)
	require.NoError(t, err)
	require.Len(t, windows, 3)

	require.Equal(t, "5h", windows[0].Window)
	require.Equal(t, fiveHourReset, windows[0].ResetAt)
	require.WithinDuration(t, now.Add(2*time.Hour).Add(-5*time.Hour), windows[0].StartAt, time.Minute)

	require.Equal(t, "weekly", windows[1].Window)
	require.Equal(t, weeklyReset, windows[1].ResetAt)
	require.WithinDuration(t, now.Add(48*time.Hour).Add(-7*24*time.Hour), windows[1].StartAt, time.Minute)

	// monthly 无 reset_at 快照：退化为 now - 30d。
	require.Equal(t, "monthly", windows[2].Window)
	require.Empty(t, windows[2].ResetAt)
	require.WithinDuration(t, now.Add(-30*24*time.Hour), windows[2].StartAt, time.Minute)

	// 每个窗口各查一次本地用量，统计口径与探测入口一致。
	require.Len(t, logs.starts, 3)
	for _, w := range windows {
		require.NotNil(t, w.WindowStats)
		require.Equal(t, int64(3), w.WindowStats.Requests)
		require.Equal(t, int64(300), w.WindowStats.Tokens)
		require.InDelta(t, 0.5, w.WindowStats.Cost, 1e-9)
		require.InDelta(t, 0.4, w.WindowStats.StandardCost, 1e-9)
		require.InDelta(t, 0.6, w.WindowStats.UserCost, 1e-9)
	}
}

func TestCNProviderQuotaService_QueryWindowStats_ExpiredResetAtFallsBackToRollingWindow(t *testing.T) {
	now := time.Now().UTC()
	account := minimaxCodingAccountWithExtra(map[string]any{
		"minimax_5h_reset_at": now.Add(-time.Hour).Format(time.RFC3339),
	})
	logs := &cnWindowStatsLogRepo{stats: &usagestats.AccountStats{}}
	svc := newCNWindowStatsService(account, logs)

	windows, err := svc.QueryWindowStats(context.Background(), account.ID)
	require.NoError(t, err)
	require.Len(t, windows, 3)
	require.WithinDuration(t, now.Add(-5*time.Hour), windows[0].StartAt, time.Minute)
}

func TestCNProviderQuotaService_QueryWindowStats_SkipsFailedWindow(t *testing.T) {
	account := minimaxCodingAccountWithExtra(nil)
	logs := &cnWindowStatsLogRepo{err: errors.New("db down")}
	svc := newCNWindowStatsService(account, logs)

	windows, err := svc.QueryWindowStats(context.Background(), account.ID)
	require.NoError(t, err)
	require.Empty(t, windows)
}

func TestCNProviderQuotaService_QueryWindowStats_RejectsUnsupportedAccounts(t *testing.T) {
	logs := &cnWindowStatsLogRepo{stats: &usagestats.AccountStats{}}

	// 非 MiniMax 的国产 coding 账号：窗口口径不同，暂不提供。
	svc := newCNWindowStatsService(codingAccount(PlatformKimi), logs)
	_, err := svc.QueryWindowStats(context.Background(), 1)
	requireReason(t, err, "CN_QUOTA_WINDOW_STATS_UNSUPPORTED")
	require.Empty(t, logs.starts)

	// payg 账号没有滚动窗口。
	svc = newCNWindowStatsService(paygAccount(PlatformMiniMax), logs)
	_, err = svc.QueryWindowStats(context.Background(), 2)
	requireReason(t, err, "CN_QUOTA_NOT_CODING_PLAN")
	require.Empty(t, logs.starts)
}

func TestCNProviderQuotaService_QueryWindowStats_RequiresUsageLogRepo(t *testing.T) {
	svc := NewCNProviderQuotaService(&fakeCNProbeAccountRepo{account: minimaxCodingAccountWithExtra(nil)}, nil, &recordingHTTPUpstream{}, nil)
	_, err := svc.QueryWindowStats(context.Background(), 25)
	requireReason(t, err, "CN_QUOTA_NOT_CONFIGURED")
}
