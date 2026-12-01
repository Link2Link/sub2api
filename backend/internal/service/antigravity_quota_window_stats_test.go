package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type antigravityModelStatsRepo struct {
	usageBatchLogRepoStub
	starts    []time.Time
	accountID int64
	source    string
	failStart time.Time
	models    []usagestats.ModelStat
}

func (r *antigravityModelStatsRepo) GetModelStatsWithFiltersBySource(_ context.Context, start, _ time.Time, _, _, accountID, _ int64, _ *int16, _ *bool, _ *int8, source string) ([]usagestats.ModelStat, error) {
	r.starts = append(r.starts, start)
	r.accountID, r.source = accountID, source
	if start.Equal(r.failStart) {
		return nil, errors.New("test query failure")
	}
	return r.models, nil
}

func TestAntigravityModelInQuotaGroup(t *testing.T) {
	cases := []struct {
		group, model  string
		separateArgon bool
		want          bool
	}{
		{"gemini", "gemini-3.8-flash", false, true},
		{"gemini", "models/gemini-3.1-pro-high", false, true},
		{"gemini", "gemini-3.1-flash-image", false, false}, // image models have their own quota
		{"gemini", "claude-sonnet-4-6", false, false},
		{"gemini", "gemini-4-argon-high", false, true}, // Ultra: Argon shares the Gemini quota
		{"gemini", "gemini-4-argon-high", true, false}, // Pro: Argon has its own group
		{"gemini-argon-wtu", "gemini-4-argon-low", true, true},
		{"gemini-argon-wtu", "gemini-3.8-flash", true, false},
		{"3p", "claude-opus-4-6-thinking", false, true},
		{"3p", "gpt-oss-120b-medium", false, true},
		{"3p", "gemini-3.8-flash", false, false},
		{"unknown", "claude-sonnet-4-6", false, false}, // unknown groups get no figures
		{"gemini-future", "gemini-3.8-flash", false, false},
		{"3p", "  ", false, false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, antigravityModelInQuotaGroup(tc.group, tc.model, tc.separateArgon), "%s / %s / separateArgon=%v", tc.group, tc.model, tc.separateArgon)
	}
}

func TestAddAntigravityQuotaWindowStats(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	gemini5h, geminiWeekly := now.Add(3*time.Hour), now.Add(6*24*time.Hour)
	argon5h := gemini5h // started together with the Gemini 5h window: one shared query
	thirdWeekly := now.Add(2 * 24 * time.Hour)
	groups := []*AntigravityQuotaGroup{
		{Key: "gemini", Windows: []*AntigravityQuotaWindow{
			{Window: "5h", Utilization: 4, ResetsAt: &gemini5h},
			{Window: "weekly", Utilization: 1, ResetsAt: &geminiWeekly},
		}},
		{Key: "gemini-argon-wtu", Windows: []*AntigravityQuotaWindow{
			{Window: "5h", Utilization: 10, ResetsAt: &argon5h},
		}},
		{Key: "3p", Windows: []*AntigravityQuotaWindow{
			{Window: "5h"}, // idle: no reset time, so no known start
			{Window: "weekly", Utilization: 25, ResetsAt: &thirdWeekly},
		}},
	}
	repo := &antigravityModelStatsRepo{models: []usagestats.ModelStat{
		{Model: "gemini-3.8-flash", Requests: 2, TotalTokens: 200, AccountCost: 0.5, Cost: 0.4, ActualCost: 0.05},
		{Model: "gemini-3.1-pro-high", Requests: 1, TotalTokens: 100, AccountCost: 0.25, Cost: 0.2, ActualCost: 0.03},
		{Model: "gemini-4-argon-high", Requests: 3, TotalTokens: 300, AccountCost: 1, Cost: 1, ActualCost: 0.1},
		{Model: "gemini-3.1-flash-image", Requests: 5, TotalTokens: 500, AccountCost: 9, Cost: 9, ActualCost: 9},
		{Model: "claude-opus-4-6-thinking", Requests: 4, TotalTokens: 400, AccountCost: 2, Cost: 1.5, ActualCost: 0.2},
	}}
	svc := &AccountUsageService{usageLogRepo: repo}

	svc.addAntigravityQuotaWindowStats(t.Context(), 42, groups, now)

	// One query per distinct window start, on the upstream model of the account's requests.
	require.Len(t, repo.starts, 3)
	require.True(t, gemini5h.Add(-5*time.Hour).Equal(repo.starts[0]))
	require.True(t, geminiWeekly.Add(-7*24*time.Hour).Equal(repo.starts[1]))
	require.True(t, thirdWeekly.Add(-7*24*time.Hour).Equal(repo.starts[2]))
	require.Equal(t, int64(42), repo.accountID)
	require.Equal(t, usagestats.ModelSourceUpstream, repo.source)

	// Gemini excludes Argon (its own group here) and image models.
	want := &WindowStats{Requests: 3, Tokens: 300, Cost: 0.75, StandardCost: 0.6, UserCost: 0.08}
	for _, window := range groups[0].Windows {
		require.NotNil(t, window.WindowStats)
		require.Equal(t, want.Requests, window.WindowStats.Requests)
		require.Equal(t, want.Tokens, window.WindowStats.Tokens)
		require.InDelta(t, want.Cost, window.WindowStats.Cost, 1e-9)
		require.InDelta(t, want.StandardCost, window.WindowStats.StandardCost, 1e-9)
		require.InDelta(t, want.UserCost, window.WindowStats.UserCost, 1e-9)
	}
	require.Equal(t, int64(3), groups[1].Windows[0].WindowStats.Requests)
	require.InDelta(t, 1.0, groups[1].Windows[0].WindowStats.Cost, 1e-9)
	require.Nil(t, groups[2].Windows[0].WindowStats, "an idle window has no start, so no stats")
	require.Equal(t, int64(4), groups[2].Windows[1].WindowStats.Requests)
	require.InDelta(t, 2.0, groups[2].Windows[1].WindowStats.Cost, 1e-9)
}

func TestAddAntigravityQuotaWindowStats_ArgonSharesGeminiWithoutOwnGroup(t *testing.T) {
	now := time.Now()
	reset := now.Add(time.Hour)
	groups := []*AntigravityQuotaGroup{{Key: "gemini", Windows: []*AntigravityQuotaWindow{{Window: "5h", ResetsAt: &reset}}}}
	repo := &antigravityModelStatsRepo{models: []usagestats.ModelStat{
		{Model: "gemini-3.8-flash", Requests: 1, AccountCost: 0.5},
		{Model: "gemini-4-argon-high", Requests: 1, AccountCost: 1},
	}}
	(&AccountUsageService{usageLogRepo: repo}).addAntigravityQuotaWindowStats(t.Context(), 1, groups, now)
	require.Equal(t, int64(2), groups[0].Windows[0].WindowStats.Requests)
	require.InDelta(t, 1.5, groups[0].Windows[0].WindowStats.Cost, 1e-9)
}

func TestAddAntigravityQuotaWindowStats_SkipsUnknownStartsAndIsolatesFailures(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	expired, farFuture, ok5h, okWeekly := now.Add(-time.Minute), now.Add(8*24*time.Hour), now.Add(time.Hour), now.Add(24*time.Hour)
	groups := []*AntigravityQuotaGroup{{Key: "gemini", Windows: []*AntigravityQuotaWindow{
		{Window: "5h", ResetsAt: &expired},       // already reset: the next window has not started
		{Window: "weekly", ResetsAt: &farFuture}, // would start in the future
		{Window: "daily", ResetsAt: &ok5h},       // unknown window length
		{Window: "5h", ResetsAt: &ok5h},          // query fails
		{Window: "weekly", ResetsAt: &okWeekly},
	}}}
	repo := &antigravityModelStatsRepo{
		failStart: ok5h.Add(-5 * time.Hour),
		models:    []usagestats.ModelStat{{Model: "gemini-3.8-flash", Requests: 1, AccountCost: 0.5}},
	}
	(&AccountUsageService{usageLogRepo: repo}).addAntigravityQuotaWindowStats(t.Context(), 1, groups, now)
	require.Len(t, repo.starts, 2)
	for i := 0; i < 4; i++ {
		require.Nil(t, groups[0].Windows[i].WindowStats, "window %d", i)
	}
	require.NotNil(t, groups[0].Windows[4].WindowStats)
	require.InDelta(t, 0.5, groups[0].Windows[4].WindowStats.Cost, 1e-9)
}

func TestAddAntigravityQuotaWindowStats_RepoWithoutModelStatsIsNoop(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	groups := []*AntigravityQuotaGroup{{Key: "gemini", Windows: []*AntigravityQuotaWindow{{Window: "5h", ResetsAt: &reset}}}}
	(&AccountUsageService{usageLogRepo: &usageBatchLogRepoStub{}}).addAntigravityQuotaWindowStats(t.Context(), 1, groups, time.Now())
	(&AccountUsageService{}).addAntigravityQuotaWindowStats(t.Context(), 1, groups, time.Now())
	require.Nil(t, groups[0].Windows[0].WindowStats)
}
