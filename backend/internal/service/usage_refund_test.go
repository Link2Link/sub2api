//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type usageRefundRepoStub struct {
	breakdownCalls []usageRefundBreakdownCall
	items          []UsageRefundBreakdownItem
	truncated      bool
	recent         []UsageRefund
	applyCmds      []*UsageRefundCommand
	applyResult    *UsageRefund
	applyErr       error
}

type usageRefundBreakdownCall struct {
	userID     int64
	start, end time.Time
	limit      int
}

func (s *usageRefundRepoStub) ListBreakdown(_ context.Context, userID int64, start, end time.Time, limit int) ([]UsageRefundBreakdownItem, bool, error) {
	s.breakdownCalls = append(s.breakdownCalls, usageRefundBreakdownCall{userID: userID, start: start, end: end, limit: limit})
	return s.items, s.truncated, nil
}

func (s *usageRefundRepoStub) ListRecentByUser(context.Context, int64, int) ([]UsageRefund, error) {
	return s.recent, nil
}

func (s *usageRefundRepoStub) Apply(_ context.Context, cmd *UsageRefundCommand) (*UsageRefund, error) {
	s.applyCmds = append(s.applyCmds, cmd)
	if s.applyErr != nil {
		return nil, s.applyErr
	}
	if s.applyResult != nil {
		return s.applyResult, nil
	}
	return &UsageRefund{
		ID:           1,
		UserID:       cmd.UserID,
		PeriodDays:   cmd.PeriodDays,
		RangeStart:   cmd.RangeStart,
		RangeEnd:     cmd.RangeEnd,
		GroupIDs:     cmd.GroupIDs,
		Models:       cmd.Models,
		RatioPercent: cmd.RatioPercent,
		RequestCount: 3,
		RefundAmount: 1.5,
	}, nil
}

type usageRefundUserRepoStub struct {
	UserRepository
	err error
}

func (s *usageRefundUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &User{ID: id}, nil
}

type usageRefundAuthInvalidatorStub struct {
	userIDs []int64
}

func (s *usageRefundAuthInvalidatorStub) InvalidateAuthCacheByKey(context.Context, string) {}
func (s *usageRefundAuthInvalidatorStub) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.userIDs = append(s.userIDs, userID)
}
func (s *usageRefundAuthInvalidatorStub) InvalidateAuthCacheByGroupID(context.Context, int64) {}

var usageRefundTestLoc = time.FixedZone("UTC+8", 8*3600)

func newUsageRefundTestService(repo *usageRefundRepoStub, now time.Time) (*UsageRefundService, *usageRefundAuthInvalidatorStub) {
	invalidator := &usageRefundAuthInvalidatorStub{}
	svc := NewUsageRefundService(repo, &usageRefundUserRepoStub{}, nil, invalidator, &config.Config{RunMode: config.RunModeStandard})
	svc.now = func() time.Time { return now }
	svc.location = func() *time.Location { return usageRefundTestLoc }
	return svc, invalidator
}

func TestUsageRefundRangeStart_NaturalDays(t *testing.T) {
	end := time.Date(2026, 12, 1, 16, 19, 30, 0, usageRefundTestLoc)
	cases := map[int]time.Time{
		1: time.Date(2026, 12, 1, 0, 0, 0, 0, usageRefundTestLoc),
		3: time.Date(2026, 11, 29, 0, 0, 0, 0, usageRefundTestLoc),
		7: time.Date(2026, 11, 25, 0, 0, 0, 0, usageRefundTestLoc),
	}
	for days, want := range cases {
		require.True(t, want.Equal(UsageRefundRangeStart(end, days, usageRefundTestLoc)), "period_days=%d", days)
	}

	// 截止时刻以 UTC 表示时，仍按站点时区的日界计算：UTC 2026-11-30 17:00 = 北京时间 12-01 01:00
	utcEnd := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	require.True(t, time.Date(2026, 12, 1, 0, 0, 0, 0, usageRefundTestLoc).Equal(UsageRefundRangeStart(utcEnd, 1, usageRefundTestLoc)))
}

func TestUsageRefundRangeStart_DSTKeepsMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	// 2026-03-08 美东进入夏令时；近 3 天的起点必须仍是本地 00:00。
	end := time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	start := UsageRefundRangeStart(end, 3, loc)
	require.Equal(t, time.Date(2026, 3, 7, 0, 0, 0, 0, loc), start)
	require.Equal(t, 0, start.Hour())
}

func TestUsageRefundService_PreviewUsesNaturalDayWindow(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 19, 30, 123456789, time.UTC) // 北京时间 16:19:30.123456789
	repo := &usageRefundRepoStub{items: []UsageRefundBreakdownItem{{GroupID: 1, Model: "m", RefundableCount: 2, RefundableAmount: 3}}}
	svc, _ := newUsageRefundTestService(repo, now)

	preview, err := svc.Preview(context.Background(), 7, 3)
	require.NoError(t, err)
	require.Equal(t, int64(7), preview.UserID)
	require.Equal(t, 3, preview.PeriodDays)
	require.Equal(t, "UTC+8", preview.Timezone)
	require.True(t, preview.RangeStart.Equal(time.Date(2026, 11, 29, 0, 0, 0, 0, usageRefundTestLoc)))
	// 截止时刻截断到微秒（与 timestamptz 精度一致），执行时原样回传可得到同一区间
	require.True(t, preview.RangeEnd.Equal(now.Truncate(time.Microsecond)))
	require.Len(t, preview.Items, 1)
	require.NotNil(t, preview.RecentRefunds)

	require.Len(t, repo.breakdownCalls, 1)
	require.Equal(t, int64(7), repo.breakdownCalls[0].userID)
	require.Equal(t, usageRefundBreakdownLimit, repo.breakdownCalls[0].limit)
}

func TestUsageRefundService_PreviewRejectsInvalidPeriodAndMissingUser(t *testing.T) {
	now := time.Now()
	repo := &usageRefundRepoStub{}
	svc, _ := newUsageRefundTestService(repo, now)

	for _, days := range []int{0, 2, 5, 30, -1} {
		_, err := svc.Preview(context.Background(), 1, days)
		require.ErrorIs(t, err, ErrUsageRefundInvalidPeriod, "period_days=%d", days)
	}

	svc.userRepo = &usageRefundUserRepoStub{err: ErrUserNotFound}
	_, err := svc.Preview(context.Background(), 1, 1)
	require.ErrorIs(t, err, ErrUserNotFound)
	require.Empty(t, repo.breakdownCalls)
}

func TestUsageRefundService_ApplyBuildsNormalizedCommand(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	rangeEnd := now.Add(-5 * time.Minute).Add(789 * time.Nanosecond)
	repo := &usageRefundRepoStub{}
	svc, invalidator := newUsageRefundTestService(repo, now)

	refund, err := svc.Apply(context.Background(), UsageRefundApplyInput{
		UserID:         9,
		PeriodDays:     7,
		RangeEnd:       rangeEnd,
		GroupIDs:       []int64{5, 0, 5, 2},
		Models:         []string{" claude-sonnet ", "", "claude-opus", "claude-sonnet"},
		RatioPercent:   50,
		Notes:          "  outage  ",
		OperatorUserID: 3,
	})
	require.NoError(t, err)
	require.NotNil(t, refund)

	require.Len(t, repo.applyCmds, 1)
	cmd := repo.applyCmds[0]
	require.Equal(t, int64(9), cmd.UserID)
	require.Equal(t, 7, cmd.PeriodDays)
	require.True(t, cmd.RangeEnd.Equal(rangeEnd.Truncate(time.Microsecond)))
	require.True(t, cmd.RangeStart.Equal(time.Date(2026, 11, 25, 0, 0, 0, 0, usageRefundTestLoc)))
	require.Equal(t, []int64{0, 2, 5}, cmd.GroupIDs)
	require.Equal(t, []string{"claude-opus", "claude-sonnet"}, cmd.Models)
	require.Equal(t, 50, cmd.RatioPercent)
	require.Equal(t, "outage", cmd.Notes)
	require.NotNil(t, cmd.OperatorUserID)
	require.Equal(t, int64(3), *cmd.OperatorUserID)
	require.Len(t, cmd.RedeemCode, 32)

	// 提交后失效认证快照（余额预检读取的缓存）
	require.Equal(t, []int64{9}, invalidator.userIDs)
}

func TestUsageRefundService_ApplyValidation(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	valid := UsageRefundApplyInput{UserID: 1, PeriodDays: 1, RangeEnd: now.Add(-time.Minute), RatioPercent: 100}

	cases := []struct {
		name   string
		mutate func(*UsageRefundApplyInput)
		want   error
	}{
		{"invalid period", func(in *UsageRefundApplyInput) { in.PeriodDays = 2 }, ErrUsageRefundInvalidPeriod},
		{"ratio zero", func(in *UsageRefundApplyInput) { in.RatioPercent = 0 }, ErrUsageRefundInvalidRatio},
		{"ratio above 100", func(in *UsageRefundApplyInput) { in.RatioPercent = 101 }, ErrUsageRefundInvalidRatio},
		{"missing range end", func(in *UsageRefundApplyInput) { in.RangeEnd = time.Time{} }, ErrUsageRefundPreviewExpired},
		{"preview too old", func(in *UsageRefundApplyInput) { in.RangeEnd = now.Add(-31 * time.Minute) }, ErrUsageRefundPreviewExpired},
		{"range end in future", func(in *UsageRefundApplyInput) { in.RangeEnd = now.Add(2 * time.Minute) }, ErrUsageRefundPreviewExpired},
		{"negative group", func(in *UsageRefundApplyInput) { in.GroupIDs = []int64{-1} }, ErrUsageRefundInvalidFilter},
		{"model too long", func(in *UsageRefundApplyInput) { in.Models = []string{string(make([]byte, 101))} }, ErrUsageRefundInvalidFilter},
		{"too many groups", func(in *UsageRefundApplyInput) { in.GroupIDs = make([]int64, usageRefundMaxFilterValues+1) }, ErrUsageRefundInvalidFilter},
		{"invalid user", func(in *UsageRefundApplyInput) { in.UserID = 0 }, ErrUserNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &usageRefundRepoStub{}
			svc, invalidator := newUsageRefundTestService(repo, now)
			input := valid
			tc.mutate(&input)
			_, err := svc.Apply(context.Background(), input)
			require.ErrorIs(t, err, tc.want)
			require.Empty(t, repo.applyCmds)
			require.Empty(t, invalidator.userIDs)
		})
	}

	t.Run("within clock skew is accepted", func(t *testing.T) {
		repo := &usageRefundRepoStub{}
		svc, _ := newUsageRefundTestService(repo, now)
		input := valid
		input.RangeEnd = now.Add(30 * time.Second)
		_, err := svc.Apply(context.Background(), input)
		require.NoError(t, err)
	})
}

func TestUsageRefundService_ApplyEmptyTodayRangeIsNothingToRefund(t *testing.T) {
	// 截止时刻恰为站点时区 00:00，只返还「今天」时区间为空。
	midnight := time.Date(2026, 12, 1, 0, 0, 0, 0, usageRefundTestLoc)
	repo := &usageRefundRepoStub{}
	svc, _ := newUsageRefundTestService(repo, midnight.Add(time.Minute))

	_, err := svc.Apply(context.Background(), UsageRefundApplyInput{UserID: 1, PeriodDays: 1, RangeEnd: midnight, RatioPercent: 100})
	require.ErrorIs(t, err, ErrUsageRefundNothingToRefund)
	require.Empty(t, repo.applyCmds)
}

func TestUsageRefundService_ApplyPropagatesRepoErrorWithoutInvalidation(t *testing.T) {
	now := time.Now()
	repo := &usageRefundRepoStub{applyErr: ErrUsageRefundNothingToRefund}
	svc, invalidator := newUsageRefundTestService(repo, now)

	_, err := svc.Apply(context.Background(), UsageRefundApplyInput{UserID: 1, PeriodDays: 3, RangeEnd: now, RatioPercent: 100})
	require.ErrorIs(t, err, ErrUsageRefundNothingToRefund)
	require.Equal(t, 409, infraerrors.Code(err))
	require.Empty(t, invalidator.userIDs)
}

func TestUsageRefundService_SimpleModeAndUnavailable(t *testing.T) {
	now := time.Now()
	repo := &usageRefundRepoStub{}
	svc, _ := newUsageRefundTestService(repo, now)
	svc.cfg = &config.Config{RunMode: config.RunModeSimple}

	_, err := svc.Preview(context.Background(), 1, 1)
	require.ErrorIs(t, err, ErrUsageRefundSimpleMode)
	_, err = svc.Apply(context.Background(), UsageRefundApplyInput{UserID: 1, PeriodDays: 1, RangeEnd: now, RatioPercent: 100})
	require.ErrorIs(t, err, ErrUsageRefundSimpleMode)
	require.Empty(t, repo.breakdownCalls)
	require.Empty(t, repo.applyCmds)

	var nilSvc *UsageRefundService
	_, err = nilSvc.Preview(context.Background(), 1, 1)
	require.True(t, errors.Is(err, ErrUsageRefundUnavailable))
}

func TestUsageRefundService_NotesAreTruncated(t *testing.T) {
	long := make([]rune, usageRefundMaxNotesRunes+20)
	for i := range long {
		long[i] = '返'
	}
	require.Equal(t, usageRefundMaxNotesRunes, len([]rune(truncateUsageRefundNotes(string(long)))))
	require.Equal(t, "ok", truncateUsageRefundNotes(" ok "))
}
