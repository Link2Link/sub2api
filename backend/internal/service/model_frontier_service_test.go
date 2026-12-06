package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type frontierSettingRepoStub struct {
	mu     sync.Mutex
	values map[string]string
}

func newFrontierSettingRepoStub() *frontierSettingRepoStub {
	return &frontierSettingRepoStub{values: map[string]string{}}
}

func (r *frontierSettingRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	v, err := r.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *frontierSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *frontierSettingRepoStub) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}

func (r *frontierSettingRepoStub) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (r *frontierSettingRepoStub) SetMultiple(context.Context, map[string]string) error { return nil }

func (r *frontierSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}

func (r *frontierSettingRepoStub) Delete(context.Context, string) error { return nil }

// frontierStatsRepoStub 只实现评测用到的两个方法；其余 UsageLogRepository 方法由嵌入的 nil 接口占位。
type frontierStatsRepoStub struct {
	UsageLogRepository
	cost      []usagestats.ModelFrontierCostStat
	tps       map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat
	costCalls atomic.Int32
	tpsKeys   []usagestats.ModelEffortKey
	tpsLimit  int
}

func (r *frontierStatsRepoStub) GetModelFrontierCostStats(context.Context, time.Time, time.Time) ([]usagestats.ModelFrontierCostStat, error) {
	r.costCalls.Add(1)
	return r.cost, nil
}

func (r *frontierStatsRepoStub) GetModelFrontierRecentTPS(_ context.Context, _, _ time.Time, keys []usagestats.ModelEffortKey, limit int) ([]usagestats.ModelFrontierTPSStat, error) {
	r.tpsKeys = append([]usagestats.ModelEffortKey(nil), keys...)
	r.tpsLimit = limit
	out := make([]usagestats.ModelFrontierTPSStat, 0, len(keys))
	for _, k := range keys {
		if v, ok := r.tps[k]; ok {
			out = append(out, v)
		}
	}
	return out, nil
}

func frontierCost(model, effort string, requests int64, tokens int64, cost float64) usagestats.ModelFrontierCostStat {
	return usagestats.ModelFrontierCostStat{
		ModelEffortKey: usagestats.ModelEffortKey{Model: model, ReasoningEffort: effort},
		Requests:       requests,
		BilledRequests: requests,
		BilledTokens:   tokens,
		ActualCost:     cost,
	}
}

func frontierTPS(model, effort string, samples int64, avg float64) usagestats.ModelFrontierTPSStat {
	return usagestats.ModelFrontierTPSStat{
		ModelEffortKey: usagestats.ModelEffortKey{Model: model, ReasoningEffort: effort},
		SampleCount:    samples,
		AvgOutputTPS:   &avg,
	}
}

func newAAStubServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != artificialAnalysisModelsPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-api-key") != "aa-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid key aa-bad"}`))
			return
		}
		page := r.URL.Query().Get("page")
		w.Header().Set("Content-Type", "application/json")
		if page == "" || page == "1" {
			_, _ = w.Write([]byte(`{"tier":"free","intelligence_index_version":5,"pagination":{"page":1,"page_size":2,"total_pages":2,"has_more":true},
				"data":[
					{"id":"a","name":"Claude Opus 4.5 (Reasoning)","slug":"claude-opus-4-5-thinking","release_date":"2025-11-24","model_creator":{"name":"Anthropic","color":"#d97757"},"evaluations":{"artificial_analysis_intelligence_index":60}},
					{"id":"b","name":"Claude Opus 4.5 (Non-reasoning)","slug":"claude-opus-4-5","model_creator":{"name":"Anthropic","color":"#d97757"},"evaluations":{"artificial_analysis_intelligence_index":50}}
				]}`))
			return
		}
		_, _ = w.Write([]byte(`{"tier":"free","intelligence_index_version":5,"pagination":{"page":2,"page_size":2,"total_pages":2,"has_more":false},
			"data":[
				{"id":"c","name":"GPT-5 (high)","slug":"gpt-5","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":68}},
				{"id":"d","name":"No Score Model","slug":"none","evaluations":{"artificial_analysis_intelligence_index":null}}
			]}`))
	}))
}

func TestModelFrontierServiceBuildsSnapshot(t *testing.T) {
	var hits atomic.Int32
	server := newAAStubServer(t, &hits)
	defer server.Close()

	settings := newFrontierSettingRepoStub()
	cfg, _ := json.Marshal(ArtificialAnalysisConfig{APIKey: "aa-key", Aliases: "internal-model => 33\nhidden-* => -"})
	settings.values[SettingKeyArtificialAnalysisConfig] = string(cfg)

	stats := &frontierStatsRepoStub{
		cost: []usagestats.ModelFrontierCostStat{
			// 带日期/不带日期两个名字命中同一 AA 变体 + 同一推理强度 → 合并为一个点。
			frontierCost("claude-opus-4-5-20251101", "high", 30, 2_000_000, 6),
			frontierCost("claude-opus-4-5", "high", 10, 1_000_000, 3),
			frontierCost("claude-opus-4-5", "", 8, 1_000_000, 1.5),
			frontierCost("gpt-5", "high", 3, 500_000, 2), // 计费请求 < 5，不出成本，但有 TPS
			frontierCost("internal-model", "", 20, 4_000_000, 1),
			frontierCost("hidden-model", "", 50, 1_000_000, 1),
			frontierCost("mystery-model", "", 12, 1_000_000, 1),
		},
		tps: map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat{
			{Model: "claude-opus-4-5-20251101", ReasoningEffort: "high"}: frontierTPS("claude-opus-4-5-20251101", "high", 30, 40),
			{Model: "claude-opus-4-5", ReasoningEffort: "high"}:          frontierTPS("claude-opus-4-5", "high", 10, 80),
			{Model: "gpt-5", ReasoningEffort: "high"}:                    frontierTPS("gpt-5", "high", 6, 100),
			{Model: "claude-opus-4-5", ReasoningEffort: ""}:              frontierTPS("claude-opus-4-5", "", 3, 70), // 样本不足
		},
	}

	svc := NewModelFrontierService(settings, stats, server.Client())
	svc.baseURL = server.URL

	resp, err := svc.GetFrontier(context.Background(), "", true)
	require.NoError(t, err)
	require.Equal(t, "7d", resp.Window)
	require.Equal(t, int32(2), hits.Load(), "two AA pages fetched synchronously on first use")
	require.Equal(t, ModelFrontierRecentSamples, stats.tpsLimit)
	require.Len(t, stats.tpsKeys, 5, "TPS only queried for matched buckets")
	require.Equal(t, 3, resp.Source.ModelCount)
	require.Equal(t, "5", resp.Source.IndexVersion)
	require.True(t, resp.Source.Configured)

	byKey := map[string]ModelFrontierPoint{}
	for _, p := range resp.Points {
		byKey[p.Model+"@"+p.ReasoningEffort] = p
	}
	require.Len(t, resp.Points, 4)

	merged := byKey["claude-opus-4-5-20251101@high"]
	require.Equal(t, []string{"claude-opus-4-5-20251101", "claude-opus-4-5"}, merged.Models)
	require.Equal(t, int64(40), merged.Requests)
	require.InDelta(t, 3.0, *merged.CostPerMillion, 1e-9) // (6+3)/(3M) × 1e6
	require.InDelta(t, 50.0, *merged.AvgOutputTPS, 1e-9)  // (30×40 + 10×80) / 40
	require.Equal(t, "Claude Opus 4.5 (Reasoning)", merged.AAName)
	require.Equal(t, "#d97757", merged.CreatorColor)
	require.Equal(t, FrontierMatchApprox, merged.MatchType)

	noEffort := byKey["claude-opus-4-5@"]
	require.NotNil(t, noEffort.CostPerMillion)
	require.Nil(t, noEffort.AvgOutputTPS)

	gpt := byKey["gpt-5@high"]
	require.Nil(t, gpt.CostPerMillion)
	require.InDelta(t, 100.0, *gpt.AvgOutputTPS, 1e-9)
	require.Equal(t, FrontierMatchExact, gpt.MatchType)
	require.InDelta(t, 68.0, gpt.Intelligence, 1e-9)

	manual := byKey["internal-model@"]
	require.Equal(t, "manual", manual.ScoreSource)
	require.InDelta(t, 33.0, manual.Intelligence, 1e-9)
	require.InDelta(t, 0.25, *manual.CostPerMillion, 1e-9)

	require.Len(t, resp.Unmatched, 1)
	require.Equal(t, "mystery-model", resp.Unmatched[0].Model)

	// 用户视图：隐藏经营数据与诊断信息；缓存命中不再查库。
	userResp, err := svc.GetFrontier(context.Background(), "7d", false)
	require.NoError(t, err)
	require.Equal(t, int32(1), stats.costCalls.Load())
	require.Nil(t, userResp.Unmatched)
	for _, p := range userResp.Points {
		require.Zero(t, p.Requests)
		require.Zero(t, p.ActualCost)
		require.Zero(t, p.BilledTokens)
	}
	encoded, _ := json.Marshal(userResp)
	require.NotContains(t, string(encoded), `"requests"`)
	require.NotContains(t, string(encoded), `"actual_cost"`)
	// 管理视图的缓存不被用户视图裁剪污染。
	adminAgain, err := svc.GetFrontier(context.Background(), "7d", true)
	require.NoError(t, err)
	require.NotZero(t, adminAgain.Points[0].Requests)

	_, err = svc.GetFrontier(context.Background(), "2d", false)
	require.Error(t, err)
}

func TestModelFrontierServiceConfigAndRefreshErrors(t *testing.T) {
	var hits atomic.Int32
	server := newAAStubServer(t, &hits)
	defer server.Close()

	settings := newFrontierSettingRepoStub()
	stats := &frontierStatsRepoStub{}
	svc := NewModelFrontierService(settings, stats, server.Client())
	svc.baseURL = server.URL

	view, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.False(t, view.APIKeyConfigured)

	_, err = svc.RefreshSource(context.Background())
	require.Error(t, err, "refresh requires an API key")

	bad := "aa-bad"
	view, err = svc.UpdateConfig(context.Background(), ModelFrontierConfigUpdate{APIKey: &bad})
	require.NoError(t, err, "saving succeeds even when the first fetch fails")
	require.True(t, view.APIKeyConfigured)
	require.Contains(t, view.Source.LastError, "HTTP 401")
	require.NotContains(t, view.Source.LastError, "aa-bad", "API key must be redacted from errors")
	require.Zero(t, view.Source.ModelCount)

	aliases := "broken line"
	_, err = svc.UpdateConfig(context.Background(), ModelFrontierConfigUpdate{Aliases: &aliases})
	require.Error(t, err)

	good := "aa-key"
	view, err = svc.UpdateConfig(context.Background(), ModelFrontierConfigUpdate{APIKey: &good})
	require.NoError(t, err)
	require.Empty(t, view.Source.LastError)
	require.Equal(t, 3, view.Source.ModelCount)
	require.NotNil(t, view.Source.FetchedAt)

	stored := settings.values[SettingKeyArtificialAnalysisConfig]
	require.Contains(t, stored, "aa-key")
	encodedView, _ := json.Marshal(view)
	require.NotContains(t, string(encodedView), "aa-key", "config view never echoes the key")

	empty := ""
	view, err = svc.UpdateConfig(context.Background(), ModelFrontierConfigUpdate{APIKey: &empty})
	require.NoError(t, err)
	require.True(t, view.APIKeyConfigured, "empty key keeps the existing one")

	view, err = svc.UpdateConfig(context.Background(), ModelFrontierConfigUpdate{ClearAPIKey: true})
	require.NoError(t, err)
	require.False(t, view.APIKeyConfigured)
	require.Equal(t, 3, view.Source.ModelCount, "cached catalog stays usable after the key is cleared")
}

func TestModelFrontierServiceStaleCatalogRefreshesInBackground(t *testing.T) {
	var hits atomic.Int32
	server := newAAStubServer(t, &hits)
	defer server.Close()

	settings := newFrontierSettingRepoStub()
	cfg, _ := json.Marshal(ArtificialAnalysisConfig{APIKey: "aa-key"})
	settings.values[SettingKeyArtificialAnalysisConfig] = string(cfg)
	old := time.Now().Add(-48 * time.Hour)
	snap, _ := json.Marshal(artificialAnalysisSnapshot{FetchedAt: &old, Models: []ArtificialAnalysisModel{{ID: "x", Slug: "gpt-5", Name: "GPT-5 (high)", Intelligence: 61}}})
	settings.values[SettingKeyArtificialAnalysisSnapshot] = string(snap)

	stats := &frontierStatsRepoStub{cost: []usagestats.ModelFrontierCostStat{frontierCost("gpt-5", "high", 10, 1_000_000, 2)}}
	svc := NewModelFrontierService(settings, stats, server.Client())
	svc.baseURL = server.URL

	resp, err := svc.GetFrontier(context.Background(), "1d", true)
	require.NoError(t, err)
	require.Len(t, resp.Points, 1)
	require.InDelta(t, 61.0, resp.Points[0].Intelligence, 1e-9, "stale snapshot served immediately")

	require.Eventually(t, func() bool {
		return hits.Load() >= 2 && svc.currentCatalog(context.Background()).snapshot.FetchedAt.After(old)
	}, 5*time.Second, 20*time.Millisecond)

	resp, err = svc.GetFrontier(context.Background(), "1d", true)
	require.NoError(t, err)
	require.InDelta(t, 68.0, resp.Points[0].Intelligence, 1e-9, "refresh invalidates cached frontier")
}
