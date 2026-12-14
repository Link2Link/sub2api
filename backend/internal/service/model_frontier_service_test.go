package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	now := time.Now().UTC()
	return usagestats.ModelFrontierCostStat{
		ModelEffortKey:  usagestats.ModelEffortKey{Model: model, ReasoningEffort: effort},
		Requests:        requests,
		BilledRequests:  requests,
		BilledTokens:    tokens,
		ActualCost:      cost,
		LastUsedAt:      &now,
		DecayedRequests: float64(requests),
	}
}

func frontierCostWithActivity(model, effort string, requests int64, tokens int64, cost float64, lastUsedAt time.Time, decayed float64) usagestats.ModelFrontierCostStat {
	ts := lastUsedAt.UTC()
	return usagestats.ModelFrontierCostStat{
		ModelEffortKey:  usagestats.ModelEffortKey{Model: model, ReasoningEffort: effort},
		Requests:        requests,
		BilledRequests:  requests,
		BilledTokens:    tokens,
		ActualCost:      cost,
		LastUsedAt:      &ts,
		DecayedRequests: decayed,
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
			// 带日期/不带日期两个名字与未声明强度的请求都取同一 AA 最高档位 → 合并为一个点（30+15+10=55 >= 50）。
			frontierCost("claude-opus-4-5-20251101", "high", 30, 2_000_000, 6),
			frontierCost("claude-opus-4-5", "high", 15, 1_000_000, 3),
			frontierCost("claude-opus-4-5", "", 10, 1_000_000, 1.5),
			// 调用次数低于 50 的模型，即使有有效 TPS 样本也不纳入绘图，且不触发 TPS 查询。
			frontierCost("gpt-5", "high", 49, 500_000, 2),
			frontierCost("internal-model", "", 60, 4_000_000, 1),
			frontierCost("hidden-model", "", 80, 1_000_000, 1),
			frontierCost("mystery-model", "", 12, 1_000_000, 1),
		},
		tps: map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat{
			{Model: "claude-opus-4-5-20251101", ReasoningEffort: "high"}: frontierTPS("claude-opus-4-5-20251101", "high", 30, 40),
			{Model: "claude-opus-4-5", ReasoningEffort: "high"}:          frontierTPS("claude-opus-4-5", "high", 10, 80),
			{Model: "gpt-5", ReasoningEffort: "high"}:                    frontierTPS("gpt-5", "high", 49, 100),
			{Model: "claude-opus-4-5", ReasoningEffort: ""}:              frontierTPS("claude-opus-4-5", "", 3, 70),
		},
	}

	svc := NewModelFrontierService(settings, stats, server.Client())
	svc.baseURL = server.URL

	resp, err := svc.GetFrontier(context.Background(), "", true)
	require.NoError(t, err)
	require.Equal(t, "7d", resp.Window)
	require.Equal(t, ModelFrontierMinRequests, resp.MinRequests)
	require.Equal(t, ModelFrontierMinTPSSamples, resp.MinTPSSamples)
	require.Equal(t, 72, resp.DecayHalfLifeHours)
	require.InDelta(t, ModelFrontierMinDecayedRequests, resp.MinDecayedRequests, 1e-9)
	require.Equal(t, 7, resp.MaxIdleDays)
	require.Equal(t, int32(2), hits.Load(), "two AA pages fetched synchronously on first use")
	require.Equal(t, ModelFrontierRecentSamples, stats.tpsLimit)
	require.Len(t, stats.tpsKeys, 4, "TPS only queried for eligible matched buckets")
	require.Equal(t, 3, resp.Source.ModelCount)
	require.Equal(t, "5", resp.Source.IndexVersion)
	require.True(t, resp.Source.Configured)

	byKey := map[string]ModelFrontierPoint{}
	for _, p := range resp.Points {
		byKey[p.Model+"@"+p.ReasoningEffort] = p
	}
	require.Len(t, resp.Points, 2)
	_, hasLowVolumeGPT5 := byKey["gpt-5@"]
	require.False(t, hasLowVolumeGPT5, "models with fewer than 50 calls must be excluded from both charts")

	merged := byKey["claude-opus-4-5-20251101@"]
	require.Equal(t, []string{"claude-opus-4-5-20251101", "claude-opus-4-5"}, merged.Models)
	require.Equal(t, int64(55), merged.Requests)
	require.InDelta(t, 55.0, merged.DecayedRequests, 1e-9)
	require.NotNil(t, merged.LastUsedAt)
	require.InDelta(t, 2.625, *merged.CostPerMillion, 1e-9)     // (6+3+1.5)/(4M) × 1e6
	require.InDelta(t, 2210.0/43.0, *merged.AvgOutputTPS, 1e-9) // (30×40 + 10×80 + 3×70) / 43
	require.Equal(t, "Claude Opus 4.5 (Reasoning)", merged.AAName)
	require.Equal(t, "reasoning", merged.ScoreReasoningEffort)
	require.Equal(t, "#d97757", merged.CreatorColor)
	require.Equal(t, FrontierMatchHighest, merged.MatchType)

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
		require.Zero(t, p.DecayedRequests)
		require.Nil(t, p.LastUsedAt)
		require.Zero(t, p.ActualCost)
		require.Zero(t, p.BilledTokens)
	}
	encoded, _ := json.Marshal(userResp)
	require.NotContains(t, string(encoded), `"requests"`)
	require.NotContains(t, string(encoded), `"decayed_requests"`)
	require.NotContains(t, string(encoded), `"last_used_at"`)
	require.NotContains(t, string(encoded), `"actual_cost"`)
	// 管理视图的缓存不被用户视图裁剪污染。
	adminAgain, err := svc.GetFrontier(context.Background(), "7d", true)
	require.NoError(t, err)
	require.NotZero(t, adminAgain.Points[0].Requests)
	require.NotZero(t, adminAgain.Points[0].DecayedRequests)
	require.NotNil(t, adminAgain.Points[0].LastUsedAt)

	_, err = svc.GetFrontier(context.Background(), "2d", false)
	require.Error(t, err)
}

func TestModelFrontierServiceUsesHighestAAScoreAndAggregatesEfforts(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != artificialAnalysisModelsPath || r.Header.Get("x-api-key") != "aa-key" {
			http.Error(w, "unexpected request", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tier":"free","intelligence_index_version":5,"pagination":{"page":1,"page_size":7,"total_pages":1,"has_more":false},
			"data":[
				{"id":"astra-low","name":"GPT-6.3 Astra (Low)","slug":"gpt-6-3-astra-low","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":43}},
				{"id":"astra-medium","name":"GPT-6.3 Astra (Medium)","slug":"gpt-6-3-astra-medium","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":57}},
				{"id":"astra-high","name":"GPT-6.3 Astra (High)","slug":"gpt-6-3-astra-high","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":61}},
				{"id":"astra-xhigh","name":"GPT-6.3 Astra (Xhigh)","slug":"gpt-6-3-astra-xhigh","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":62}},
				{"id":"astra-max","name":"GPT-6.3 Astra (Max)","slug":"gpt-6-3-astra-max","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":64}},
				{"id":"astra-persistent","name":"GPT-6.3 Astra (Persistent)","slug":"gpt-6-3-astra-persistent","model_creator":{"name":"OpenAI","color":"#000000"},"evaluations":{"artificial_analysis_intelligence_index":63}}
			]}`))
	}))
	defer server.Close()

	settings := newFrontierSettingRepoStub()
	cfg, _ := json.Marshal(ArtificialAnalysisConfig{APIKey: "aa-key"})
	settings.values[SettingKeyArtificialAnalysisConfig] = string(cfg)
	stats := &frontierStatsRepoStub{
		cost: []usagestats.ModelFrontierCostStat{
			frontierCost("gpt-6.3-astra", "medium", 30, 1_000, 1),
			frontierCost("gpt-6.3-astra", "xhigh", 25, 1_000, 1),
		},
		tps: map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat{
			{Model: "gpt-6.3-astra", ReasoningEffort: "medium"}: frontierTPS("gpt-6.3-astra", "medium", 10, 10),
			{Model: "gpt-6.3-astra", ReasoningEffort: "xhigh"}:  frontierTPS("gpt-6.3-astra", "xhigh", 10, 20),
		},
	}

	svc := NewModelFrontierService(settings, stats, server.Client())
	svc.baseURL = server.URL
	resp, err := svc.GetFrontier(context.Background(), "7d", true)
	require.NoError(t, err)
	require.Equal(t, int32(1), hits.Load())
	require.Equal(t, ModelFrontierMinRequests, resp.MinRequests)
	require.Equal(t, ModelFrontierMinTPSSamples, resp.MinTPSSamples)
	require.Len(t, resp.Points, 1)

	p := resp.Points[0]
	require.Equal(t, int64(55), p.Requests)
	require.Equal(t, "GPT-6.3 Astra (Max)", p.AAName)
	require.Equal(t, "gpt-6-3-astra-max", p.AASlug)
	require.Equal(t, "max", p.ScoreReasoningEffort)
	require.Equal(t, FrontierMatchHighest, p.MatchType)
	require.InDelta(t, 64.0, p.Intelligence, 1e-9)
	require.InDelta(t, 1_000.0, *p.CostPerMillion, 1e-9)
	require.Equal(t, int64(20), p.TPSSampleCount)
	require.InDelta(t, 15.0, *p.AvgOutputTPS, 1e-9)
}

func TestModelFrontierServiceMinCallsAndForgettingMechanism(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	settings := newFrontierSettingRepoStub()
	cfg, _ := json.Marshal(ArtificialAnalysisConfig{
		Aliases: strings.Join([]string{
			"active-model => 60",
			"merged-active => 58",
			"low-calls => 65",
			"decayed-out => 65",
			"idle-expired => 64",
		}, "\n"),
	})
	settings.values[SettingKeyArtificialAnalysisConfig] = string(cfg)

	stats := &frontierStatsRepoStub{
		cost: []usagestats.ModelFrontierCostStat{
			// 活跃模型：满足 >= 50 次、未超过 7 天闲置、衰减后 >= 25。
			frontierCostWithActivity("active-model", "high", 120, 2_000_000, 4, now.Add(-2*time.Hour), 82.4),
			// 多档位合并后达标：旧档位 25 次(衰减 6) + 新档位 30 次(衰减 24) => 55 次、衰减 30、最近 1 小时活跃。
			frontierCostWithActivity("merged-active", "medium", 25, 1_000_000, 1, now.Add(-6*24*time.Hour), 6.0),
			frontierCostWithActivity("merged-active", "xhigh", 30, 1_000_000, 1, now.Add(-1*time.Hour), 24.0),
			// 调用不足 50 次（49 次）：即使极新且 TPS 极高，也不能出现在成本或速度图中。
			frontierCostWithActivity("low-calls", "max", 49, 1_000_000, 1, now.Add(-5*time.Minute), 49.0),
			// 30d 窗口曾有 71 次调用（类似 claude-fable-5-2），最近 6.9 天前仅零星调用，衰减值仅 2.5 < 25 → 遗忘淘汰。
			frontierCostWithActivity("decayed-out", "max", 71, 1_000_000, 1, now.Add(-166*time.Hour), 2.5),
			// 早期调用量很大（衰减值仍 > 25），但已超过 7 天未调用（8 天前）→ 闲置硬淘汰。
			frontierCostWithActivity("idle-expired", "high", 2000, 1_000_000, 1, now.Add(-8*24*time.Hour), 315.0),
		},
		tps: map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat{
			{Model: "active-model", ReasoningEffort: "high"}:    frontierTPS("active-model", "high", 50, 75),
			{Model: "merged-active", ReasoningEffort: "medium"}: frontierTPS("merged-active", "medium", 10, 40),
			{Model: "merged-active", ReasoningEffort: "xhigh"}:  frontierTPS("merged-active", "xhigh", 10, 60),
			{Model: "low-calls", ReasoningEffort: "max"}:        frontierTPS("low-calls", "max", 49, 102),
			{Model: "decayed-out", ReasoningEffort: "max"}:      frontierTPS("decayed-out", "max", 50, 102),
			{Model: "idle-expired", ReasoningEffort: "high"}:    frontierTPS("idle-expired", "high", 50, 95),
		},
	}

	svc := NewModelFrontierService(settings, stats, nil)
	svc.now = func() time.Time { return now }

	resp, err := svc.GetFrontier(context.Background(), "30d", true)
	require.NoError(t, err)

	gotModels := make([]string, 0, len(resp.Points))
	for _, p := range resp.Points {
		gotModels = append(gotModels, p.Model)
	}
	require.Equal(t, []string{"active-model", "merged-active"}, gotModels)
	require.Len(t, stats.tpsKeys, 3, "only eligible models trigger TPS queries")

	// 验证合并点的衰减值与最近调用时间取正确聚合结果。
	merged := resp.Points[1]
	require.Equal(t, int64(55), merged.Requests)
	require.InDelta(t, 30.0, merged.DecayedRequests, 1e-9)
	require.NotNil(t, merged.LastUsedAt)
	require.Equal(t, now.Add(-1*time.Hour), *merged.LastUsedAt)
	require.NotNil(t, merged.AvgOutputTPS)
	require.InDelta(t, 50.0, *merged.AvgOutputTPS, 1e-9)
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

	stats := &frontierStatsRepoStub{cost: []usagestats.ModelFrontierCostStat{frontierCost("gpt-5", "high", 60, 1_000_000, 2)}}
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
