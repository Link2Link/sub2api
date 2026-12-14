package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"golang.org/x/sync/singleflight"
)

// 模型评测（成本/速度 vs 智能）：
//   - 智能分来自 Artificial Analysis Intelligence Index（管理员配置 AA API Key，服务端每 24h 拉取一次免费接口并落库）；
//   - 成本坐标按统一 token 配比和模型标准价计算，窗口实付均价保留作参考；
//   - 速度 = 全站最近 50 次有效请求的端到端输出 TPS 均值；
//   - 统计查询按 (请求模型, 实际转发推理强度) 分桶，服务层再将同一模型的所有档位合并；
//   - 智能分固定取该模型在 AA 目录中可见的最高推理档位；
//   - 绘图门槛与遗忘机制：合并后窗口内调用次数至少 50 次，且按 3 天半衰期衰减后的有效请求量 >= 25、最近 7 天内有调用才纳入绘图。
// 缓存仅存全站样本；当前用户的分组报价在读取快照副本后计算。用户端隐藏请求量和费用总额。

const (
	SettingKeyArtificialAnalysisConfig   = "artificial_analysis_config"
	SettingKeyArtificialAnalysisSnapshot = "artificial_analysis_snapshot"

	ArtificialAnalysisAttributionURL = "https://artificialanalysis.ai/"

	artificialAnalysisDefaultBaseURL = "https://artificialanalysis.ai"
	artificialAnalysisModelsPath     = "/api/v2/language/models/free"
	artificialAnalysisMaxPages       = 20
	artificialAnalysisMaxBodyBytes   = 16 << 20
	artificialAnalysisFetchTimeout   = 60 * time.Second
	artificialAnalysisRefreshEvery   = 24 * time.Hour
	artificialAnalysisRetryEvery     = time.Hour
	artificialAnalysisReloadEvery    = 10 * time.Minute

	modelFrontierCacheTTL           = 10 * time.Minute
	modelFrontierBuildTimeout       = 90 * time.Second
	ModelFrontierRecentSamples      = 50
	ModelFrontierMinRequests        = 50
	ModelFrontierMinTPSSamples      = 5
	ModelFrontierDecayHalfLife      = 72 * time.Hour
	ModelFrontierMinDecayedRequests = 25.0
	ModelFrontierMaxIdle            = 7 * 24 * time.Hour
	modelFrontierDefaultWindow      = "7d"
	modelFrontierMaxAliasLength     = 64 << 10
)

var modelFrontierWindows = map[string]time.Duration{
	"1d":  24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// ArtificialAnalysisConfig 管理员配置（存于 settings 表）。
type ArtificialAnalysisConfig struct {
	APIKey  string `json:"api_key,omitempty"`
	Aliases string `json:"aliases,omitempty"`
}

// ArtificialAnalysisModel 是 AA 模型条目中本功能用到的字段。
type ArtificialAnalysisModel struct {
	ID           string  `json:"id"`
	Slug         string  `json:"slug"`
	Name         string  `json:"name"`
	Creator      string  `json:"creator,omitempty"`
	CreatorColor string  `json:"creator_color,omitempty"`
	ReleaseDate  string  `json:"release_date,omitempty"`
	Intelligence float64 `json:"intelligence"`
}

// artificialAnalysisSnapshot 是落库的 AA 目录快照（多实例共享、重启不重复消耗配额）。
type artificialAnalysisSnapshot struct {
	FetchedAt     *time.Time                `json:"fetched_at,omitempty"`
	LastAttemptAt *time.Time                `json:"last_attempt_at,omitempty"`
	LastError     string                    `json:"last_error,omitempty"`
	IndexVersion  string                    `json:"intelligence_index_version,omitempty"`
	Tier          string                    `json:"tier,omitempty"`
	Models        []ArtificialAnalysisModel `json:"models"`
}

// ModelFrontierSourceStatus 描述智能分数据源状态。
type ModelFrontierSourceStatus struct {
	Provider       string     `json:"provider"`
	Configured     bool       `json:"configured"`
	FetchedAt      *time.Time `json:"fetched_at,omitempty"`
	ModelCount     int        `json:"model_count"`
	IndexVersion   string     `json:"intelligence_index_version,omitempty"`
	AttributionURL string     `json:"attribution_url"`
	LastAttemptAt  *time.Time `json:"last_attempt_at,omitempty"` // 仅管理端
	LastError      string     `json:"last_error,omitempty"`      // 仅管理端
}

// ModelFrontierPoint 是图上的一个点：一个请求模型对应一个 AA 最高推理档位评分。
// 该模型在窗口内的所有实际推理强度会合并到同一点。
type ModelFrontierPoint struct {
	Key                  string              `json:"key"`
	Model                string              `json:"model"`
	Models               []string            `json:"models,omitempty"`
	ReasoningEffort      string              `json:"reasoning_effort"` // 聚合点不再绑定单一实际请求档位
	ScoreReasoningEffort string              `json:"score_reasoning_effort,omitempty"`
	Requests             int64               `json:"requests,omitempty"`         // 仅管理端
	DecayedRequests      float64             `json:"decayed_requests,omitempty"` // 仅管理端（时间衰减后的有效调用次数）
	LastUsedAt           *time.Time          `json:"last_used_at,omitempty"`     // 仅管理端
	BilledTokens         int64               `json:"billed_tokens,omitempty"`    // 仅管理端
	ActualCost           float64             `json:"actual_cost,omitempty"`      // 仅管理端
	CostPerMillion       *float64            `json:"cost_per_million_tokens"`    // observed user-paid cost
	GroupCosts           []frontierGroupCost `json:"group_costs,omitempty"`
	seenGroups           map[int64]bool
	costEligible         bool
	TPSSampleCount       int64    `json:"tps_sample_count"`
	AvgOutputTPS         *float64 `json:"avg_output_tps"`
	Intelligence         float64  `json:"intelligence_index"`
	ScoreSource          string   `json:"score_source"` // artificial_analysis | manual
	AAName               string   `json:"aa_name,omitempty"`
	AASlug               string   `json:"aa_slug,omitempty"`
	Creator              string   `json:"creator,omitempty"`
	CreatorColor         string   `json:"creator_color,omitempty"`
	MatchType            string   `json:"match_type"`
}

// ModelFrontierUnmatched 列出未能匹配到智能分的模型（仅管理端，用于配置别名）。
type ModelFrontierUnmatched struct {
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	Requests        int64  `json:"requests"`
	Reason          string `json:"reason,omitempty"`
}

// ModelFrontierResponse 是模型评测接口返回体。
type ModelFrontierResponse struct {
	Window             string                    `json:"window"`
	StartTime          time.Time                 `json:"start_time"`
	EndTime            time.Time                 `json:"end_time"`
	GeneratedAt        time.Time                 `json:"generated_at"`
	RecentSampleLimit  int                       `json:"recent_sample_limit"`
	CostMix            frontierCostMix           `json:"cost_mix_percent"`
	MinRequests        int                       `json:"min_requests"`
	MinTPSSamples      int                       `json:"min_tps_samples"`
	DecayHalfLifeHours int                       `json:"decay_half_life_hours"`
	MinDecayedRequests float64                   `json:"min_decayed_requests"`
	MaxIdleDays        int                       `json:"max_idle_days"`
	Source             ModelFrontierSourceStatus `json:"source"`
	Points             []ModelFrontierPoint      `json:"points"`
	Unmatched          []ModelFrontierUnmatched  `json:"unmatched,omitempty"`
	AliasErrors        []string                  `json:"alias_errors,omitempty"`
}

// ModelFrontierConfigView 是管理端配置视图（不回显 API Key）。
type ModelFrontierConfigView struct {
	APIKeyConfigured bool                      `json:"api_key_configured"`
	Aliases          string                    `json:"aliases"`
	AliasErrors      []string                  `json:"alias_errors,omitempty"`
	Source           ModelFrontierSourceStatus `json:"source"`
}

// ModelFrontierConfigUpdate 是管理端配置更新请求；APIKey 为空表示保留原值。
type ModelFrontierConfigUpdate struct {
	APIKey      *string `json:"api_key"`
	ClearAPIKey bool    `json:"clear_api_key"`
	Aliases     *string `json:"aliases"`
}

// ModelFrontierStatsRepository 是模型评测需要的全站聚合查询（由 usage_logs 仓储实现）。
type ModelFrontierStatsRepository interface {
	GetModelFrontierCostStats(ctx context.Context, startTime, endTime time.Time) ([]usagestats.ModelFrontierCostStat, error)
	GetModelFrontierRecentTPS(ctx context.Context, startTime, endTime time.Time, keys []usagestats.ModelEffortKey, limit int) ([]usagestats.ModelFrontierTPSStat, error)
}

type aaCatalogState struct {
	snapshot *artificialAnalysisSnapshot
	index    *aaMatchIndex
	loadedAt time.Time
}

type cachedModelFrontier struct {
	resp       *ModelFrontierResponse
	generation int64
	expiresAt  time.Time
}

// ModelFrontierService 组装模型评测快照。
type ModelFrontierService struct {
	settingRepo SettingRepository
	statsRepo   ModelFrontierStatsRepository
	billing     *BillingService
	resolver    *ModelPricingResolver
	httpClient  *http.Client
	baseURL     string
	now         func() time.Time

	mu          sync.Mutex
	catalog     *aaCatalogState
	lastAttempt time.Time

	generation atomic.Int64
	cache      sync.Map // window -> *cachedModelFrontier
	sf         singleflight.Group
}

// NewModelFrontierService 创建模型评测服务；usageRepo 需实现 ModelFrontierStatsRepository。
func NewModelFrontierService(settingRepo SettingRepository, usageRepo UsageLogRepository, httpClient *http.Client) *ModelFrontierService {
	s := &ModelFrontierService{
		settingRepo: settingRepo,
		httpClient:  httpClient,
		baseURL:     artificialAnalysisDefaultBaseURL,
		now:         time.Now,
	}
	if repo, ok := usageRepo.(ModelFrontierStatsRepository); ok {
		s.statsRepo = repo
	}
	if s.httpClient == nil {
		s.httpClient = &http.Client{Timeout: artificialAnalysisFetchTimeout}
	}
	return s
}

// ProvideModelFrontierService 供 wire 使用：AA 请求复用 update.proxy_url 代理配置（与定价远程拉取一致）。
func ProvideModelFrontierService(settingRepo SettingRepository, usageRepo UsageLogRepository, billing *BillingService, resolver *ModelPricingResolver, cfg *config.Config) *ModelFrontierService {
	proxyURL := ""
	allowDirect := false
	if cfg != nil {
		proxyURL = cfg.Update.ProxyURL
		allowDirect = cfg.Security.ProxyFallback.AllowDirectOnError
	}
	client, err := httpclient.GetClient(httpclient.Options{Timeout: artificialAnalysisFetchTimeout, ProxyURL: proxyURL})
	if err != nil {
		slog.Warn("model frontier: proxy client init failed", "error", err)
		if strings.TrimSpace(proxyURL) != "" && !allowDirect {
			client = &http.Client{Transport: failingRoundTripper{err: fmt.Errorf("proxy client init failed and direct fallback is disabled")}}
		} else {
			client = nil
		}
	}
	s := NewModelFrontierService(settingRepo, usageRepo, client)
	s.billing, s.resolver = billing, resolver
	return s
}

type failingRoundTripper struct{ err error }

func (f failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// ---------------------------------------------------------------------------
// 配置
// ---------------------------------------------------------------------------

func (s *ModelFrontierService) loadConfig(ctx context.Context) (*ArtificialAnalysisConfig, error) {
	cfg := &ArtificialAnalysisConfig{}
	if s.settingRepo == nil {
		return cfg, nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyArtificialAnalysisConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return cfg, nil
		}
		return cfg, err
	}
	if strings.TrimSpace(raw) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), cfg); err != nil {
		slog.Warn("model frontier: invalid artificial analysis config JSON", "error", err)
		return &ArtificialAnalysisConfig{}, nil
	}
	return cfg, nil
}

// GetConfig 返回管理端配置视图。
func (s *ModelFrontierService) GetConfig(ctx context.Context) (*ModelFrontierConfigView, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	state := s.currentCatalog(ctx)
	_, aliasErrs := parseFrontierAliasRules(cfg.Aliases)
	return &ModelFrontierConfigView{
		APIKeyConfigured: strings.TrimSpace(cfg.APIKey) != "",
		Aliases:          cfg.Aliases,
		AliasErrors:      aliasErrs,
		Source:           s.sourceStatus(cfg, state),
	}, nil
}

// UpdateConfig 保存配置；API Key 变化时立即同步拉取一次 AA 目录（失败不影响保存，错误体现在 source.last_error）。
func (s *ModelFrontierService) UpdateConfig(ctx context.Context, update ModelFrontierConfigUpdate) (*ModelFrontierConfigView, error) {
	if s.settingRepo == nil {
		return nil, infraerrors.ServiceUnavailable("MODEL_FRONTIER_UNAVAILABLE", "settings repository not available")
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	keyChanged := false
	if update.ClearAPIKey {
		keyChanged = cfg.APIKey != ""
		cfg.APIKey = ""
	} else if update.APIKey != nil {
		if key := strings.TrimSpace(*update.APIKey); key != "" && key != cfg.APIKey {
			cfg.APIKey = key
			keyChanged = true
		}
	}
	if update.Aliases != nil {
		if len(*update.Aliases) > modelFrontierMaxAliasLength {
			return nil, infraerrors.BadRequest("INVALID_MODEL_FRONTIER_ALIASES", "alias rules are too long")
		}
		if _, aliasErrs := parseFrontierAliasRules(*update.Aliases); len(aliasErrs) > 0 {
			return nil, infraerrors.BadRequest("INVALID_MODEL_FRONTIER_ALIASES", strings.Join(aliasErrs, "; "))
		}
		cfg.Aliases = *update.Aliases
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("model frontier: marshal config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyArtificialAnalysisConfig, string(data)); err != nil {
		return nil, fmt.Errorf("model frontier: save config: %w", err)
	}
	s.invalidate()
	if keyChanged && cfg.APIKey != "" {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), artificialAnalysisFetchTimeout)
		_ = s.refreshCatalog(refreshCtx, cfg.APIKey, true)
		cancel()
	}
	return s.GetConfig(ctx)
}

// RefreshSource 立即重新拉取 AA 目录（管理端"立即刷新"）。
func (s *ModelFrontierService) RefreshSource(ctx context.Context) (*ModelFrontierConfigView, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, infraerrors.BadRequest("ARTIFICIAL_ANALYSIS_KEY_MISSING", "Artificial Analysis API key is not configured")
	}
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), artificialAnalysisFetchTimeout)
	defer cancel()
	if err := s.refreshCatalog(refreshCtx, cfg.APIKey, true); err != nil {
		return nil, infraerrors.ServiceUnavailable("ARTIFICIAL_ANALYSIS_FETCH_FAILED", err.Error())
	}
	return s.GetConfig(ctx)
}

func (s *ModelFrontierService) invalidate() {
	s.generation.Add(1)
}

// ---------------------------------------------------------------------------
// AA 目录：内存 → settings 快照 → 远程拉取
// ---------------------------------------------------------------------------

func (s *ModelFrontierService) loadSnapshot(ctx context.Context) *artificialAnalysisSnapshot {
	if s.settingRepo == nil {
		return nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyArtificialAnalysisSnapshot)
	if err != nil {
		if !errors.Is(err, ErrSettingNotFound) {
			slog.Warn("model frontier: load artificial analysis snapshot failed", "error", err)
		}
		return nil
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var snap artificialAnalysisSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		slog.Warn("model frontier: invalid artificial analysis snapshot JSON", "error", err)
		return nil
	}
	return &snap
}

func (s *ModelFrontierService) saveSnapshot(ctx context.Context, snap *artificialAnalysisSnapshot) {
	if s.settingRepo == nil || snap == nil {
		return
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err := s.settingRepo.Set(ctx, SettingKeyArtificialAnalysisSnapshot, string(data)); err != nil {
		slog.Warn("model frontier: save artificial analysis snapshot failed", "error", err)
	}
}

func (s *ModelFrontierService) setCatalog(snap *artificialAnalysisSnapshot) *aaCatalogState {
	state := &aaCatalogState{snapshot: snap, loadedAt: s.now()}
	if snap != nil && len(snap.Models) > 0 {
		state.index = newAAMatchIndex(snap.Models)
	}
	s.mu.Lock()
	s.catalog = state
	s.mu.Unlock()
	return state
}

// currentCatalog 返回内存中的目录；超过 reload 间隔时从 settings 重新读取（感知其他实例的刷新）。
func (s *ModelFrontierService) currentCatalog(ctx context.Context) *aaCatalogState {
	s.mu.Lock()
	state := s.catalog
	s.mu.Unlock()
	if state != nil && s.now().Sub(state.loadedAt) < artificialAnalysisReloadEvery {
		return state
	}
	return s.setCatalog(s.loadSnapshot(ctx))
}

func snapshotFresh(snap *artificialAnalysisSnapshot, now time.Time) bool {
	return snap != nil && snap.FetchedAt != nil && len(snap.Models) > 0 && now.Sub(*snap.FetchedAt) < artificialAnalysisRefreshEvery
}

// ensureCatalog 返回可用目录，并在过期时触发刷新：无数据时同步拉取，有旧数据时后台刷新。
func (s *ModelFrontierService) ensureCatalog(ctx context.Context, cfg *ArtificialAnalysisConfig) *aaCatalogState {
	state := s.currentCatalog(ctx)
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" || snapshotFresh(state.snapshot, s.now()) {
		return state
	}
	s.mu.Lock()
	canAttempt := s.now().Sub(s.lastAttempt) >= artificialAnalysisRetryEvery
	s.mu.Unlock()
	if !canAttempt {
		return state
	}
	if state.index == nil {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), artificialAnalysisFetchTimeout)
		defer cancel()
		_ = s.refreshCatalog(refreshCtx, apiKey, false)
		return s.currentCatalog(ctx)
	}
	go func() {
		refreshCtx, cancel := context.WithTimeout(context.Background(), artificialAnalysisFetchTimeout)
		defer cancel()
		_ = s.refreshCatalog(refreshCtx, apiKey, false)
	}()
	return state
}

// refreshCatalog 拉取 AA 目录并落库；force=false 时若其他实例已刷新过则直接复用。
func (s *ModelFrontierService) refreshCatalog(ctx context.Context, apiKey string, force bool) error {
	_, err, _ := s.sf.Do("aa-refresh", func() (any, error) {
		now := s.now()
		s.mu.Lock()
		s.lastAttempt = now
		s.mu.Unlock()

		previous := s.loadSnapshot(ctx)
		if !force && snapshotFresh(previous, now) {
			s.setCatalog(previous)
			s.invalidate()
			return nil, nil
		}

		fetched, fetchErr := s.fetchArtificialAnalysis(ctx, apiKey)
		attemptAt := now
		if fetchErr != nil {
			slog.Warn("model frontier: fetch artificial analysis failed", "error", fetchErr)
			snap := previous
			if snap == nil {
				snap = &artificialAnalysisSnapshot{}
			}
			snap.LastAttemptAt = &attemptAt
			snap.LastError = fetchErr.Error()
			s.saveSnapshot(ctx, snap)
			s.setCatalog(snap)
			return nil, fetchErr
		}
		fetched.FetchedAt = &attemptAt
		fetched.LastAttemptAt = &attemptAt
		s.saveSnapshot(ctx, fetched)
		s.setCatalog(fetched)
		s.invalidate()
		return nil, nil
	})
	return err
}

type artificialAnalysisFreeResponse struct {
	Tier                     string          `json:"tier"`
	IntelligenceIndexVersion json.RawMessage `json:"intelligence_index_version"`
	Pagination               struct {
		Page       int  `json:"page"`
		TotalPages int  `json:"total_pages"`
		HasMore    bool `json:"has_more"`
	} `json:"pagination"`
	Data []struct {
		ID           string  `json:"id"`
		Name         string  `json:"name"`
		Slug         string  `json:"slug"`
		ReleaseDate  *string `json:"release_date"`
		ModelCreator *struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"model_creator"`
		Evaluations map[string]*float64 `json:"evaluations"`
	} `json:"data"`
}

func (s *ModelFrontierService) fetchArtificialAnalysis(ctx context.Context, apiKey string) (*artificialAnalysisSnapshot, error) {
	snap := &artificialAnalysisSnapshot{Models: make([]ArtificialAnalysisModel, 0, 512)}
	seen := make(map[string]bool)
	for page := 1; page <= artificialAnalysisMaxPages; page++ {
		resp, err := s.fetchArtificialAnalysisPage(ctx, apiKey, page)
		if err != nil {
			return nil, err
		}
		if page == 1 {
			snap.Tier = resp.Tier
			snap.IndexVersion = strings.Trim(strings.TrimSpace(string(resp.IntelligenceIndexVersion)), `"`)
			if snap.IndexVersion == "null" {
				snap.IndexVersion = ""
			}
		}
		for _, item := range resp.Data {
			score := item.Evaluations["artificial_analysis_intelligence_index"]
			if score == nil || strings.TrimSpace(item.Name) == "" {
				continue
			}
			dedupe := item.ID + "|" + item.Slug + "|" + item.Name
			if seen[dedupe] {
				continue
			}
			seen[dedupe] = true
			m := ArtificialAnalysisModel{
				ID:           item.ID,
				Slug:         item.Slug,
				Name:         strings.TrimSpace(item.Name),
				Intelligence: *score,
			}
			if item.ReleaseDate != nil {
				m.ReleaseDate = *item.ReleaseDate
			}
			if item.ModelCreator != nil {
				m.Creator = item.ModelCreator.Name
				m.CreatorColor = item.ModelCreator.Color
			}
			snap.Models = append(snap.Models, m)
		}
		if !resp.Pagination.HasMore || (resp.Pagination.TotalPages > 0 && page >= resp.Pagination.TotalPages) || len(resp.Data) == 0 {
			break
		}
	}
	if len(snap.Models) == 0 {
		return nil, errors.New("artificial analysis returned no models with an intelligence index")
	}
	return snap, nil
}

func (s *ModelFrontierService) fetchArtificialAnalysisPage(ctx context.Context, apiKey string, page int) (*artificialAnalysisFreeResponse, error) {
	endpoint := strings.TrimRight(s.baseURL, "/") + artificialAnalysisModelsPath
	if page > 1 {
		endpoint += "?page=" + url.QueryEscape(strconv.Itoa(page))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request artificial analysis: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := fmt.Sprintf("artificial analysis HTTP %d", resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			msg += " (API key invalid or not permitted)"
		case http.StatusTooManyRequests:
			msg += " (daily quota exhausted"
			if retry := strings.TrimSpace(resp.Header.Get("Retry-After")); retry != "" {
				msg += ", retry after " + retry + "s"
			}
			msg += ")"
		}
		if text := strings.TrimSpace(string(snippet)); text != "" {
			msg += ": " + strings.ReplaceAll(text, apiKey, "***")
		}
		return nil, errors.New(msg)
	}
	var out artificialAnalysisFreeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, artificialAnalysisMaxBodyBytes)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode artificial analysis response: %w", err)
	}
	return &out, nil
}

func (s *ModelFrontierService) sourceStatus(cfg *ArtificialAnalysisConfig, state *aaCatalogState) ModelFrontierSourceStatus {
	status := ModelFrontierSourceStatus{
		Provider:       "artificial_analysis",
		Configured:     cfg != nil && strings.TrimSpace(cfg.APIKey) != "",
		AttributionURL: ArtificialAnalysisAttributionURL,
	}
	if state != nil && state.snapshot != nil {
		snap := state.snapshot
		status.FetchedAt = snap.FetchedAt
		status.ModelCount = len(snap.Models)
		status.IndexVersion = snap.IndexVersion
		status.LastAttemptAt = snap.LastAttemptAt
		status.LastError = snap.LastError
	}
	return status
}

// ---------------------------------------------------------------------------
// 评测快照
// ---------------------------------------------------------------------------

// NormalizeModelFrontierWindow 校验时间窗口参数，空值返回默认 7d。
func NormalizeModelFrontierWindow(raw string) (string, bool) {
	w := strings.ToLower(strings.TrimSpace(raw))
	if w == "" {
		return modelFrontierDefaultWindow, true
	}
	if w == "24h" {
		w = "1d"
	}
	_, ok := modelFrontierWindows[w]
	return w, ok
}

// GetFrontier 返回指定窗口的评测快照；admin=false 时隐藏经营数据与诊断信息。
func (s *ModelFrontierService) GetFrontier(ctx context.Context, window string, admin bool) (*ModelFrontierResponse, error) {
	w, ok := NormalizeModelFrontierWindow(window)
	if !ok {
		return nil, infraerrors.BadRequest("INVALID_MODEL_FRONTIER_WINDOW", "window must be one of 1d, 7d, 30d")
	}
	if s.statsRepo == nil {
		return nil, infraerrors.ServiceUnavailable("MODEL_FRONTIER_UNAVAILABLE", "model frontier statistics are not supported by the usage repository")
	}

	generation := s.generation.Load()
	if cached, ok := s.cache.Load(w); ok {
		if entry, ok := cached.(*cachedModelFrontier); ok && entry.generation == generation && s.now().Before(entry.expiresAt) {
			return presentModelFrontier(entry.resp, admin), nil
		}
	}

	result, err, _ := s.sf.Do("frontier:"+w, func() (any, error) {
		buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelFrontierBuildTimeout)
		defer cancel()
		resp, buildGeneration, err := s.buildFrontier(buildCtx, w)
		if err != nil {
			return nil, err
		}
		s.cache.Store(w, &cachedModelFrontier{resp: resp, generation: buildGeneration, expiresAt: s.now().Add(modelFrontierCacheTTL)})
		return resp, nil
	})
	if err != nil {
		return nil, err
	}
	resp, _ := result.(*ModelFrontierResponse)
	if resp == nil {
		return nil, errors.New("model frontier: empty result")
	}
	return presentModelFrontier(resp, admin), nil
}

type frontierPointAccumulator struct {
	point          ModelFrontierPoint
	keys           []usagestats.ModelEffortKey
	modelWeights   map[string]int64
	seenGroups     map[int64]bool
	billedRequests int64
	tpsWeighted    float64
}

// isFrontierPointEligible 判断合并后的模型点是否满足绘图门槛与遗忘条件：
//  1. 窗口内累计调用次数 >= ModelFrontierMinRequests (50)；
//  2. 最近一次调用距今不超过 ModelFrontierMaxIdle (7 天)；
//  3. 按半衰期 ModelFrontierDecayHalfLife (3 天) 衰减后的有效请求量 >= ModelFrontierMinDecayedRequests (25)。
func isFrontierPointEligible(requests int64, decayedRequests float64, lastUsedAt *time.Time, now time.Time) bool {
	if requests < ModelFrontierMinRequests {
		return false
	}
	if lastUsedAt != nil && now.Sub(*lastUsedAt) > ModelFrontierMaxIdle {
		return false
	}
	if math.IsNaN(decayedRequests) || decayedRequests < ModelFrontierMinDecayedRequests {
		return false
	}
	return true
}

// buildFrontier 返回快照及其对应的缓存代次。代次在目录就绪后读取：同步拉取引起的失效已包含在内，
// 而构建期间后台刷新/配置变更导致的失效会让本次结果在下次读取时被丢弃重建。
func (s *ModelFrontierService) buildFrontier(ctx context.Context, window string) (*ModelFrontierResponse, int64, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, 0, err
	}
	catalog := s.ensureCatalog(ctx, cfg)
	generation := s.generation.Load()
	rules, aliasErrs := parseFrontierAliasRules(cfg.Aliases)

	now := s.now().UTC()
	start := now.Add(-modelFrontierWindows[window])
	costStats, err := s.statsRepo.GetModelFrontierCostStats(ctx, start, now)
	if err != nil {
		return nil, 0, err
	}

	resp := &ModelFrontierResponse{
		Window:             window,
		StartTime:          start,
		EndTime:            now,
		GeneratedAt:        now,
		RecentSampleLimit:  ModelFrontierRecentSamples,
		MinRequests:        ModelFrontierMinRequests,
		CostMix:            standardFrontierMix(),
		MinTPSSamples:      ModelFrontierMinTPSSamples,
		DecayHalfLifeHours: int(ModelFrontierDecayHalfLife / time.Hour),
		MinDecayedRequests: ModelFrontierMinDecayedRequests,
		MaxIdleDays:        int(ModelFrontierMaxIdle / (24 * time.Hour)),
		Source:             s.sourceStatus(cfg, catalog),
		Points:             []ModelFrontierPoint{},
		AliasErrors:        aliasErrs,
	}

	accs := make(map[string]*frontierPointAccumulator)
	order := make([]string, 0)
	for _, stat := range costStats {
		m := matchFrontierHighestScore(catalog.index, rules, stat.Model, stat.ReasoningEffort)
		if m.excluded {
			continue
		}
		if !m.matched() {
			resp.Unmatched = append(resp.Unmatched, ModelFrontierUnmatched{
				Model:           stat.Model,
				ReasoningEffort: stat.ReasoningEffort,
				Requests:        stat.Requests,
				Reason:          m.note,
			})
			continue
		}
		key := frontierPointKey(m, stat)
		acc := accs[key]
		if acc == nil {
			acc = &frontierPointAccumulator{
				point: ModelFrontierPoint{
					Key:       key,
					MatchType: m.matchType,
				},
				modelWeights: make(map[string]int64),
				seenGroups:   make(map[int64]bool),
			}
			if v := m.variant; v != nil {
				acc.point.Intelligence = v.model.Intelligence
				acc.point.ScoreSource = "artificial_analysis"
				acc.point.ScoreReasoningEffort = aaVariantEffortLabel(v)
				acc.point.AAName = v.model.Name
				acc.point.AASlug = v.model.Slug
				acc.point.Creator = v.model.Creator
				acc.point.CreatorColor = v.model.CreatorColor
			} else if m.manualScore != nil {
				acc.point.Intelligence = *m.manualScore
				acc.point.ScoreSource = "manual"
			}
			accs[key] = acc
			order = append(order, key)
		}
		for _, gid := range stat.GroupIDs {
			acc.seenGroups[gid] = true
		}
		acc.keys = append(acc.keys, stat.ModelEffortKey)
		acc.point.Requests += stat.Requests
		acc.point.DecayedRequests += stat.DecayedRequests
		if stat.LastUsedAt != nil {
			t := stat.LastUsedAt.UTC()
			if acc.point.LastUsedAt == nil || t.After(*acc.point.LastUsedAt) {
				acc.point.LastUsedAt = &t
			}
		}
		acc.modelWeights[stat.Model] += stat.Requests
		acc.billedRequests += stat.BilledRequests
		acc.point.BilledTokens += stat.BilledTokens
		acc.point.ActualCost += stat.ActualCost
		acc.point.MatchType = mergeFrontierMatchType(acc.point.MatchType, m.matchType)
	}

	eligible := make([]*frontierPointAccumulator, 0, len(order))
	keys := make([]usagestats.ModelEffortKey, 0)
	for _, key := range order {
		acc := accs[key]
		if !isFrontierPointEligible(acc.point.Requests, acc.point.DecayedRequests, acc.point.LastUsedAt, now) {
			continue
		}
		eligible = append(eligible, acc)
		keys = append(keys, acc.keys...)
	}

	tpsByKey := make(map[usagestats.ModelEffortKey]usagestats.ModelFrontierTPSStat, len(keys))
	if len(keys) > 0 {
		tpsStats, err := s.statsRepo.GetModelFrontierRecentTPS(ctx, start, now, keys, ModelFrontierRecentSamples)
		if err != nil {
			return nil, 0, err
		}
		for _, item := range tpsStats {
			tpsByKey[item.ModelEffortKey] = item
		}
	}

	for _, acc := range eligible {
		p := acc.point
		p.Model, p.Models = primaryFrontierModel(acc.modelWeights)
		p.seenGroups = acc.seenGroups
		p.costEligible = true
		if p.BilledTokens > 0 {
			v := p.ActualCost / float64(p.BilledTokens) * 1e6
			p.CostPerMillion = &v
		}
		seenKey := make(map[usagestats.ModelEffortKey]bool, len(acc.keys))
		for _, k := range acc.keys {
			if seenKey[k] {
				continue
			}
			seenKey[k] = true
			if tps, ok := tpsByKey[k]; ok && tps.AvgOutputTPS != nil && tps.SampleCount > 0 {
				p.TPSSampleCount += tps.SampleCount
				acc.tpsWeighted += *tps.AvgOutputTPS * float64(tps.SampleCount)
			}
		}
		if p.TPSSampleCount >= ModelFrontierMinTPSSamples {
			v := acc.tpsWeighted / float64(p.TPSSampleCount)
			p.AvgOutputTPS = &v
		}
		resp.Points = append(resp.Points, p)
	}
	sort.SliceStable(resp.Points, func(i, j int) bool {
		if resp.Points[i].Requests != resp.Points[j].Requests {
			return resp.Points[i].Requests > resp.Points[j].Requests
		}
		return resp.Points[i].Key < resp.Points[j].Key
	})
	sort.SliceStable(resp.Unmatched, func(i, j int) bool { return resp.Unmatched[i].Requests > resp.Unmatched[j].Requests })
	return resp, generation, nil
}

// 合并点的匹配质量保留显式别名/手动评分，其次保留最高档位自动评分。
func mergeFrontierMatchType(current, next string) string {
	if current == FrontierMatchAlias || next == FrontierMatchAlias {
		return FrontierMatchAlias
	}
	if current == FrontierMatchManual || next == FrontierMatchManual {
		return FrontierMatchManual
	}
	if current == FrontierMatchHighest || next == FrontierMatchHighest {
		return FrontierMatchHighest
	}
	if current == FrontierMatchExact && next == FrontierMatchApprox {
		return FrontierMatchApprox
	}
	return current
}

func frontierPointKey(m frontierScoreMatch, stat usagestats.ModelFrontierCostStat) string {
	if m.variant != nil {
		identity := m.variant.model.Slug
		if identity == "" {
			identity = m.variant.model.ID
		}
		return "aa:" + identity + "|" + m.variant.model.Name
	}
	if m.manualScore != nil {
		return "manual:" + stat.Model + "|" + strconv.FormatFloat(*m.manualScore, 'g', -1, 64)
	}
	return "manual:" + stat.Model
}

func primaryFrontierModel(weights map[string]int64) (string, []string) {
	models := make([]string, 0, len(weights))
	for m := range weights {
		models = append(models, m)
	}
	sort.Slice(models, func(i, j int) bool {
		if weights[models[i]] != weights[models[j]] {
			return weights[models[i]] > weights[models[j]]
		}
		return models[i] < models[j]
	})
	if len(models) <= 1 {
		return firstOrEmpty(models), nil
	}
	return models[0], models
}

func firstOrEmpty(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// presentModelFrontier 拷贝缓存快照；用户端去掉请求量/费用等经营数据与诊断信息。
func presentModelFrontier(src *ModelFrontierResponse, admin bool) *ModelFrontierResponse {
	out := *src
	out.Points = make([]ModelFrontierPoint, len(src.Points))
	copy(out.Points, src.Points)
	if admin {
		out.Unmatched = append([]ModelFrontierUnmatched(nil), src.Unmatched...)
		out.AliasErrors = append([]string(nil), src.AliasErrors...)
		return &out
	}
	out.Unmatched = nil
	out.AliasErrors = nil
	out.Source.LastError = ""
	out.Source.LastAttemptAt = nil
	for i := range out.Points {
		out.Points[i].Requests = 0
		out.Points[i].DecayedRequests = 0
		out.Points[i].LastUsedAt = nil
		out.Points[i].BilledTokens = 0
		out.Points[i].ActualCost = 0
	}
	return &out
}
