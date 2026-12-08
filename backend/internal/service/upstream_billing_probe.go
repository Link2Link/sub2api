package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	// These values live in accounts.extra so PR2 does not require a schema migration.
	UpstreamBillingProbeExtraKey            = "upstream_billing_probe"
	UpstreamBillingProbeEnabledExtraKey     = "upstream_billing_probe_enabled"
	UpstreamBillingRateSyncEnabledExtraKey  = "upstream_billing_rate_sync_enabled"
	UpstreamBillingGroupSyncEnabledExtraKey = "upstream_billing_group_sync_enabled"

	upstreamBillingProbeDefaultIntervalMinutes = 30
	upstreamBillingProbeMinIntervalMinutes     = 5
	upstreamBillingProbeMaxIntervalMinutes     = 24 * 60
	upstreamBillingProbeCycleInterval          = time.Minute
	upstreamBillingProbeRequestTimeout         = 10 * time.Second
	upstreamBillingProbeMaxBodyBytes           = 64 * 1024
	upstreamBillingUsageMaxBodyBytes           = 256 * 1024
	upstreamBillingProbeMaxPerCycle            = 20
	upstreamBillingProbeConcurrency            = 4
	upstreamBillingProbeMaxDelay               = 24 * time.Hour
	// unsupported 账号的重探间隔倍数：上游不是 sub2api 中转就不会突然长出
	// /v1/sub2api/billing，按常规 interval 重排只会持续占满每周期
	// upstreamBillingProbeMaxPerCycle 个名额。
	upstreamBillingProbeUnsupportedDelayFactor = 8
	upstreamBillingProbeAccountRateScale       = 10000.0
	upstreamBillingProbeLeaderLockKey          = "upstream:billing:probe:leader"
	upstreamBillingProbeLeaderLockTTL          = 2 * time.Minute
)

// UpstreamBillingProbeMaxBatchSize limits one manual batch and one runner cycle.
const UpstreamBillingProbeMaxBatchSize = upstreamBillingProbeMaxPerCycle

// upstreamBillingRateSyncMaxMultiplier bounds the value the automatic
// write-back may push into accounts.rate_multiplier.
//
// No other code path bounds that column from above — admins may type any
// non-negative number and the only ceiling is the DECIMAL(10,4) column itself
// (999999.9999). That ceiling is meaningless as a guard: rate_multiplier
// scales the per-request account cost that feeds quota_used, so a single
// declared 999999 would exhaust any account quota on the first request and
// poison cost reporting. 100 is picked as a deliberately generous bound: it is
// two orders of magnitude above the 1.0 default and far above any plausible
// upstream resale markup, so no legitimate declaration is rejected while an
// absurd or hostile one cannot reach the quota control plane unattended.
// It only constrains the automatic path; manual edits keep their old range.
const upstreamBillingRateSyncMaxMultiplier = 100.0

var (
	ErrUpstreamBillingGroupSyncRequiresProbe = infraerrors.BadRequest("UPSTREAM_BILLING_GROUP_SYNC_REQUIRES_PROBE", "upstream group sync requires upstream billing probe")
	ErrUpstreamBillingProbeUnavailable       = infraerrors.ServiceUnavailable(
		"UPSTREAM_BILLING_PROBE_UNAVAILABLE", "upstream billing probe is unavailable",
	)
	ErrUpstreamBillingProbeAccountInvalid = infraerrors.BadRequest(
		"UPSTREAM_BILLING_PROBE_ACCOUNT_INVALID", "account is not an API key account",
	)
	ErrUpstreamBillingProbeIdentityChanged = infraerrors.Conflict(
		"UPSTREAM_BILLING_PROBE_IDENTITY_CHANGED", "account identity changed during upstream billing probe; retry the probe",
	)
	ErrUpstreamBillingRateSyncBulkConflict = infraerrors.Conflict(
		"UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT",
		"account rate multiplier cannot be changed in bulk while upstream billing rate sync is enabled",
	)
	ErrUpstreamBillingRateSyncConflict = infraerrors.Conflict(
		"UPSTREAM_BILLING_RATE_SYNC_CONFLICT",
		"account rate multiplier cannot be changed while upstream billing rate sync is enabled",
	)
)

const (
	UpstreamBillingProbeStatusOK          = "ok"
	UpstreamBillingProbeStatusUnsupported = "unsupported"
	UpstreamBillingProbeStatusFailed      = "failed"
)

// UpstreamBillingProbeSettings controls the periodic probe runner.
type UpstreamBillingProbeSettings struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
}

// UpstreamBillingProbeSnapshot is persisted in accounts.extra. Data is kept as
// a sanitized map so future response fields do not require a database change.
type UpstreamBillingProbeSnapshot struct {
	Status        string                    `json:"status"`
	Data          map[string]any            `json:"data,omitempty"`
	Usage         *UpstreamSub2APIUsageData `json:"usage,omitempty"`
	ReceivedAt    *time.Time                `json:"received_at,omitempty"`
	FreshUntil    *time.Time                `json:"fresh_until,omitempty"`
	LastAttemptAt time.Time                 `json:"last_attempt_at"`
	NextProbeAt   time.Time                 `json:"next_probe_at"`
	FailureCount  int                       `json:"failure_count,omitempty"`
	HTTPStatus    int                       `json:"http_status,omitempty"`
	LastError     string                    `json:"last_error,omitempty"`
	// SyncedRateMultiplier records the value this probe wrote into
	// accounts.rate_multiplier. It is only set when the account opted into rate
	// sync and the declared value passed the write-back range check, so the
	// stored snapshot always answers "did this probe move the account rate, and
	// to what" without a separate history table.
	SyncedRateMultiplier *float64 `json:"synced_rate_multiplier,omitempty"`
}

// UpstreamSub2APIUsageData is a sanitized projection of an upstream Sub2API
// GET /v1/usage response captured alongside /v1/sub2api/billing, plus optional
// upstream pool account subscription windows when a site-level read-only Admin
// API Key is configured.
type UpstreamSub2APIUsageData struct {
	Mode         string                            `json:"mode,omitempty"`
	PlanName     string                            `json:"plan_name,omitempty"`
	Unit         string                            `json:"unit,omitempty"`
	Status       string                            `json:"status,omitempty"`
	Remaining    *float64                          `json:"remaining,omitempty"`
	Balance      *float64                          `json:"balance,omitempty"`
	Quota        *UpstreamSub2APIQuotaUsage        `json:"quota,omitempty"`
	RateLimits   []UpstreamSub2APIRateLimitWindow  `json:"rate_limits,omitempty"`
	Subscription *UpstreamSub2APISubscription      `json:"subscription,omitempty"`
	PoolAccounts []UpstreamSub2APIPoolAccountUsage `json:"pool_accounts,omitempty"`
	PoolGroupID  *int64                            `json:"pool_group_id,omitempty"`
	PoolError    string                            `json:"pool_error,omitempty"`
	ExpiresAt    *time.Time                        `json:"expires_at,omitempty"`
	FetchedAt    *time.Time                        `json:"fetched_at,omitempty"`
}

// UpstreamSub2APIQuotaUsage mirrors the quota block of GET /v1/usage (quota_limited mode).
type UpstreamSub2APIQuotaUsage struct {
	Limit     float64 `json:"limit"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
	Unit      string  `json:"unit,omitempty"`
}

// UpstreamSub2APIRateLimitWindow mirrors one rate_limits item of GET /v1/usage.
type UpstreamSub2APIRateLimitWindow struct {
	Window      string     `json:"window"`
	Limit       float64    `json:"limit"`
	Used        float64    `json:"used"`
	Remaining   float64    `json:"remaining"`
	WindowStart *time.Time `json:"window_start,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

// UpstreamSub2APISubscription mirrors the subscription block of GET /v1/usage.
type UpstreamSub2APISubscription struct {
	DailyUsageUSD     float64    `json:"daily_usage_usd"`
	WeeklyUsageUSD    float64    `json:"weekly_usage_usd"`
	MonthlyUsageUSD   float64    `json:"monthly_usage_usd"`
	DailyLimitUSD     *float64   `json:"daily_limit_usd,omitempty"`
	WeeklyLimitUSD    *float64   `json:"weekly_limit_usd,omitempty"`
	MonthlyLimitUSD   *float64   `json:"monthly_limit_usd,omitempty"`
	WeeklyWindowStart *time.Time `json:"weekly_window_start,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
}

// UpstreamBillingProbeResult is returned by manual probe endpoints.
type UpstreamBillingProbeResult struct {
	AccountID int64                         `json:"account_id"`
	Snapshot  *UpstreamBillingProbeSnapshot `json:"snapshot,omitempty"`
	Error     string                        `json:"error,omitempty"`
}

// UpstreamBillingRateSnapshotItem is the compact representation used by the
// account table's background refresh. It intentionally excludes credentials,
// runtime counters, and usage data from the response.
type UpstreamBillingRateSnapshotItem struct {
	AccountID int64                         `json:"account_id"`
	Snapshot  *UpstreamBillingProbeSnapshot `json:"snapshot"`
}

// BuildUpstreamBillingRateSnapshotItems projects account rows into the
// read-only payload used by the rate refresh endpoint. Decode snapshots here
// so malformed or legacy extra data is handled consistently with probe logic.
func BuildUpstreamBillingRateSnapshotItems(accounts []Account) []UpstreamBillingRateSnapshotItem {
	items := make([]UpstreamBillingRateSnapshotItem, 0, len(accounts))
	for _, account := range accounts {
		var snapshot *UpstreamBillingProbeSnapshot
		// The billing endpoint is supported by every API-key platform; limiting
		// this projection to OpenAI would make the background refresh erase the
		// other platforms' persisted snapshots from the table.
		if account.Type == AccountTypeAPIKey {
			snapshot = decodeUpstreamBillingProbeSnapshot(account.Extra)
		}
		items = append(items, UpstreamBillingRateSnapshotItem{
			AccountID: account.ID,
			Snapshot:  snapshot,
		})
	}
	return items
}

type upstreamBillingProbeResponse struct {
	Object                  string   `json:"object"`
	SchemaVersion           int      `json:"schema_version"`
	BillingScope            string   `json:"billing_scope"`
	GroupID                 *int64   `json:"group_id"`
	GroupRateMultiplier     *float64 `json:"group_rate_multiplier"`
	UserRateMultiplier      *float64 `json:"user_rate_multiplier"`
	ResolvedRateMultiplier  *float64 `json:"resolved_rate_multiplier"`
	PeakRateEnabled         *bool    `json:"peak_rate_enabled"`
	PeakStart               *string  `json:"peak_start"`
	PeakEnd                 *string  `json:"peak_end"`
	PeakRateMultiplier      *float64 `json:"peak_rate_multiplier"`
	AppliedPeakMultiplier   *float64 `json:"applied_peak_multiplier"`
	EffectiveRateMultiplier *float64 `json:"effective_rate_multiplier"`
	Timezone                *string  `json:"timezone"`
	ObservedAt              string   `json:"observed_at"`
}

// GetUpstreamBillingProbeSettings returns defaults when the setting is absent.
func (s *SettingService) GetUpstreamBillingProbeSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	defaults := defaultUpstreamBillingProbeSettings()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyUpstreamBillingProbeSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaults, nil
		}
		return nil, fmt.Errorf("get upstream billing probe settings: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return defaults, nil
	}
	settings := *defaults
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return nil, fmt.Errorf("parse upstream billing probe settings: %w", err)
	}
	if settings.IntervalMinutes == 0 {
		settings.IntervalMinutes = defaults.IntervalMinutes
	}
	normalizeUpstreamBillingProbeSettings(&settings)
	return &settings, nil
}

// SetUpstreamBillingProbeSettings validates and persists the runner settings.
func (s *SettingService) SetUpstreamBillingProbeSettings(ctx context.Context, settings *UpstreamBillingProbeSettings) error {
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("setting repository is unavailable")
	}
	if settings == nil {
		return infraerrors.BadRequest("INVALID_UPSTREAM_BILLING_PROBE_SETTINGS", "settings cannot be nil")
	}
	if settings.IntervalMinutes < upstreamBillingProbeMinIntervalMinutes || settings.IntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_INTERVAL",
			fmt.Sprintf("interval_minutes must be between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	normalizeUpstreamBillingProbeSettings(settings)
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal upstream billing probe settings: %w", err)
	}
	return s.settingRepo.Set(ctx, SettingKeyUpstreamBillingProbeSettings, string(data))
}

func defaultUpstreamBillingProbeSettings() *UpstreamBillingProbeSettings {
	return &UpstreamBillingProbeSettings{Enabled: true, IntervalMinutes: upstreamBillingProbeDefaultIntervalMinutes}
}

func normalizeUpstreamBillingProbeSettings(settings *UpstreamBillingProbeSettings) {
	if settings.IntervalMinutes < upstreamBillingProbeMinIntervalMinutes {
		settings.IntervalMinutes = upstreamBillingProbeMinIntervalMinutes
	}
	if settings.IntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		settings.IntervalMinutes = upstreamBillingProbeMaxIntervalMinutes
	}
}

// UpstreamBillingProbeService discovers a remote Sub2API billing snapshot.
type UpstreamBillingProbeService struct {
	accountRepo        AccountRepository
	accountTestService *AccountTestService
	settingService     *SettingService
	encryptor          SecretEncryptor

	parentCtx    context.Context
	parentCancel context.CancelFunc
	wg           sync.WaitGroup
	mu           sync.Mutex
	started      bool
	stopped      bool
	cycleMu      sync.Mutex
	probeGroup   singleflight.Group
	probeSlots   chan struct{}
	now          func() time.Time
	lockCache    LeaderLockCache
	db           *sql.DB
	instanceID   string
}

type upstreamBillingProbeSnapshotWriter interface {
	UpdateUpstreamBillingProbeSnapshot(context.Context, *Account, *UpstreamBillingProbeSnapshot, *float64, BillingGroupInfo) error
}

type upstreamBillingProbeDueAccountLister interface {
	ListDueUpstreamBillingProbeAccounts(context.Context, time.Time, int) ([]Account, error)
}

func NewUpstreamBillingProbeService(
	accountRepo AccountRepository,
	accountTestService *AccountTestService,
	settingService *SettingService,
) *UpstreamBillingProbeService {
	ctx, cancel := context.WithCancel(context.Background())
	return &UpstreamBillingProbeService{
		accountRepo:        accountRepo,
		accountTestService: accountTestService,
		settingService:     settingService,
		parentCtx:          ctx,
		parentCancel:       cancel,
		probeSlots:         make(chan struct{}, upstreamBillingProbeConcurrency),
		now:                time.Now,
		instanceID:         uuid.NewString(),
	}
}

func (s *UpstreamBillingProbeService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// SetEncryptor attaches the AES-GCM encryptor used for site-level upstream Admin API Keys.
func (s *UpstreamBillingProbeService) SetEncryptor(encryptor SecretEncryptor) {
	if s == nil {
		return
	}
	s.encryptor = encryptor
}

// ProvideUpstreamBillingProbeService starts the process-wide periodic runner.
func ProvideUpstreamBillingProbeService(
	accountRepo AccountRepository,
	accountTestService *AccountTestService,
	settingService *SettingService,
	encryptor SecretEncryptor,
	lockCache LeaderLockCache,
	db *sql.DB,
) *UpstreamBillingProbeService {
	svc := NewUpstreamBillingProbeService(accountRepo, accountTestService, settingService)
	svc.SetEncryptor(encryptor)
	svc.SetLeaderLock(lockCache, db)
	svc.Start()
	return svc
}

func (s *UpstreamBillingProbeService) Start() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()
	go s.runLoop()
}

func (s *UpstreamBillingProbeService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.parentCancel()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *UpstreamBillingProbeService) runLoop() {
	defer s.wg.Done()
	_ = s.RunDue(s.parentCtx)
	ticker := time.NewTicker(upstreamBillingProbeCycleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.parentCtx.Done():
			return
		case <-ticker.C:
			if err := s.RunDue(s.parentCtx); err != nil {
				logger.LegacyPrintf("service.upstream_billing_probe", "run_due_failed: err=%v", err)
			}
		}
	}
}

// RunDue executes at most one bounded batch of due accounts.
func (s *UpstreamBillingProbeService) RunDue(ctx context.Context) error {
	if s == nil || s.accountRepo == nil {
		return nil
	}
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()

	settings, err := s.getSettings(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	runRelease, acquired, lockErr := s.tryAcquireLeaderLock(ctx, upstreamBillingProbeLeaderLockKey)
	if lockErr != nil {
		return fmt.Errorf("acquire upstream billing probe leader lock: %w", lockErr)
	}
	if !acquired {
		return nil
	}
	defer runRelease()

	lockNow := time.Now()
	cadenceRelease, acquired, lockErr := s.tryAcquireLeaderLock(ctx, upstreamBillingProbeLeaderLockKeyAt(lockNow))
	if lockErr != nil {
		return fmt.Errorf("acquire upstream billing probe cadence lock: %w", lockErr)
	}
	if !acquired {
		return nil
	}
	defer releaseUpstreamBillingProbeLeaderLock(cadenceRelease, lockNow.Truncate(upstreamBillingProbeCycleInterval).Add(upstreamBillingProbeCycleInterval))

	now := s.currentTime()
	accounts, err := s.listDueAccounts(ctx, now)
	if err != nil {
		return fmt.Errorf("list enabled upstream billing probes: %w", err)
	}
	due := make([]Account, 0, len(accounts))
	for i := range accounts {
		account := accounts[i]
		if !isUpstreamBillingProbeAccount(&account) || !account.IsActive() || !upstreamBillingProbeEnabled(&account) {
			continue
		}
		snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra)
		if snapshot != nil && !snapshot.NextProbeAt.IsZero() && now.Before(snapshot.NextProbeAt) {
			continue
		}
		due = append(due, account)
	}
	sort.SliceStable(due, func(i, j int) bool {
		left := decodeUpstreamBillingProbeSnapshot(due[i].Extra)
		right := decodeUpstreamBillingProbeSnapshot(due[j].Extra)
		leftUnset := left == nil || left.NextProbeAt.IsZero()
		rightUnset := right == nil || right.NextProbeAt.IsZero()
		if leftUnset && rightUnset {
			return due[i].ID < due[j].ID
		}
		if leftUnset {
			return true
		}
		if rightUnset {
			return false
		}
		return left.NextProbeAt.Before(right.NextProbeAt)
	})
	if len(due) > upstreamBillingProbeMaxPerCycle {
		due = due[:upstreamBillingProbeMaxPerCycle]
	}

	var group errgroup.Group
	for i := range due {
		accountID := due[i].ID
		group.Go(func() error {
			if _, probeErr := s.probeScheduledAccount(ctx, accountID, settings.IntervalMinutes); probeErr != nil {
				logger.LegacyPrintf("service.upstream_billing_probe", "probe_due_failed: account_id=%d err=%v", accountID, probeErr)
			}
			return nil
		})
	}
	return group.Wait()
}

func (s *UpstreamBillingProbeService) listDueAccounts(ctx context.Context, now time.Time) ([]Account, error) {
	if lister, ok := s.accountRepo.(upstreamBillingProbeDueAccountLister); ok {
		return lister.ListDueUpstreamBillingProbeAccounts(ctx, now, upstreamBillingProbeMaxPerCycle)
	}
	// Non-production repositories and older adapters keep the generic path. The
	// runner still truncates before issuing network requests.
	return s.accountRepo.FindByExtraField(ctx, UpstreamBillingProbeEnabledExtraKey, true)
}

func (s *UpstreamBillingProbeService) getSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	if s.settingService == nil {
		return defaultUpstreamBillingProbeSettings(), nil
	}
	return s.settingService.GetUpstreamBillingProbeSettings(ctx)
}

func (s *UpstreamBillingProbeService) GetSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	return s.getSettings(ctx)
}

func (s *UpstreamBillingProbeService) UpdateSettings(ctx context.Context, settings *UpstreamBillingProbeSettings) error {
	if s == nil || s.settingService == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	return s.settingService.SetUpstreamBillingProbeSettings(ctx, settings)
}

// ProbeAccount performs one manual or scheduled probe. Manual calls ignore both switches.
func (s *UpstreamBillingProbeService) ProbeAccount(ctx context.Context, accountID int64) (*UpstreamBillingProbeSnapshot, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return nil, err
	}
	return s.probeAccount(ctx, accountID, settings.IntervalMinutes)
}

// ProbeAccountUsage fetches only upstream Sub2API GET /v1/usage and merges the
// result into the persisted upstream_billing_probe snapshot so the account page
// can display and refresh upstream subscription / quota / balance usage directly.
func (s *UpstreamBillingProbeService) ProbeAccountUsage(ctx context.Context, accountID int64) (*UpstreamBillingProbeSnapshot, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return nil, err
	}
	key := "usage:" + strconv.FormatInt(accountID, 10)
	value, err, _ := s.probeGroup.Do(key, func() (any, error) {
		select {
		case s.probeSlots <- struct{}{}:
			defer func() { <-s.probeSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		account, loadErr := s.accountRepo.GetByID(ctx, accountID)
		if loadErr != nil {
			return nil, loadErr
		}
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
		return s.probeLoadedAccountUsage(ctx, account, settings.IntervalMinutes)
	})
	if err != nil {
		return nil, err
	}
	snapshot, ok := value.(*UpstreamBillingProbeSnapshot)
	if !ok {
		return nil, fmt.Errorf("invalid upstream usage probe result")
	}
	return snapshot, nil
}

func (s *UpstreamBillingProbeService) probeAccount(ctx context.Context, accountID int64, intervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	return s.probeAccountWithMode(ctx, accountID, intervalMinutes, false)
}

func (s *UpstreamBillingProbeService) probeScheduledAccount(ctx context.Context, accountID int64, intervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	return s.probeAccountWithMode(ctx, accountID, intervalMinutes, true)
}

func (s *UpstreamBillingProbeService) probeAccountWithMode(ctx context.Context, accountID int64, intervalMinutes int, requireEnabled bool) (*UpstreamBillingProbeSnapshot, error) {
	key := strconv.FormatInt(accountID, 10)
	value, err, _ := s.probeGroup.Do(key, func() (any, error) {
		select {
		case s.probeSlots <- struct{}{}:
			defer func() { <-s.probeSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		account, loadErr := s.accountRepo.GetByID(ctx, accountID)
		if loadErr != nil {
			return nil, loadErr
		}
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
		if requireEnabled {
			if !account.IsActive() || !upstreamBillingProbeEnabled(account) {
				return nil, nil
			}
			if snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra); snapshot != nil &&
				!snapshot.NextProbeAt.IsZero() && s.currentTime().Before(snapshot.NextProbeAt) {
				return nil, nil
			}
		}
		return s.probeLoadedAccount(ctx, account, intervalMinutes)
	})
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, nil
	}
	snapshot, ok := value.(*UpstreamBillingProbeSnapshot)
	if !ok {
		return nil, fmt.Errorf("invalid upstream billing probe result")
	}
	return snapshot, nil
}

// ProbeAccounts performs a bounded manual batch with the same concurrency limit as the runner.
func (s *UpstreamBillingProbeService) ProbeAccounts(ctx context.Context, accountIDs []int64) []UpstreamBillingProbeResult {
	if len(accountIDs) > upstreamBillingProbeMaxPerCycle {
		accountIDs = accountIDs[:upstreamBillingProbeMaxPerCycle]
	}
	results := make([]UpstreamBillingProbeResult, len(accountIDs))
	if s == nil || s.accountRepo == nil {
		for i, accountID := range accountIDs {
			results[i] = UpstreamBillingProbeResult{AccountID: accountID, Error: ErrUpstreamBillingProbeUnavailable.Error()}
		}
		return results
	}
	settings, settingsErr := s.getSettings(ctx)
	if settingsErr != nil {
		for i, accountID := range accountIDs {
			results[i] = UpstreamBillingProbeResult{AccountID: accountID, Error: safeProbeError(settingsErr)}
		}
		return results
	}
	var group errgroup.Group
	for i, accountID := range accountIDs {
		i, accountID := i, accountID
		results[i].AccountID = accountID
		group.Go(func() error {
			snapshot, err := s.probeAccount(ctx, accountID, settings.IntervalMinutes)
			if err != nil {
				results[i].Error = safeProbeError(err)
				return nil
			}
			results[i].Snapshot = snapshot
			return nil
		})
	}
	_ = group.Wait()
	return results
}

func upstreamBillingProbeLeaderLockKeyAt(now time.Time) string {
	return fmt.Sprintf("%s:%d", upstreamBillingProbeLeaderLockKey, now.Unix()/int64(upstreamBillingProbeCycleInterval/time.Second))
}

func (s *UpstreamBillingProbeService) tryAcquireLeaderLock(ctx context.Context, key string) (func(), bool, error) {
	lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s.lockCache != nil {
		acquired, err := s.lockCache.TryAcquireLeaderLock(lockCtx, key, s.instanceID, upstreamBillingProbeLeaderLockTTL)
		if err != nil {
			return nil, false, err
		}
		if !acquired {
			return nil, false, nil
		}
		return func() {
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer releaseCancel()
			_ = s.lockCache.ReleaseLeaderLock(releaseCtx, key, s.instanceID)
		}, true, nil
	}
	if s.db != nil {
		return tryAcquireDBAdvisoryLockWithError(lockCtx, s.db, hashAdvisoryLockID(key))
	}
	return func() {}, true, nil
}

func releaseUpstreamBillingProbeLeaderLock(release func(), releaseAt time.Time) {
	delay := time.Until(releaseAt)
	if delay <= 0 {
		release()
		return
	}
	time.AfterFunc(delay, release)
}

func (s *UpstreamBillingProbeService) SetAccountEnabled(ctx context.Context, accountID int64, enabled bool) error {
	if s == nil || s.accountRepo == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return err
	}
	if !isUpstreamBillingProbeAccount(account) {
		return ErrUpstreamBillingProbeAccountInvalid
	}
	updates := map[string]any{UpstreamBillingProbeEnabledExtraKey: enabled}
	if !enabled {
		updates[UpstreamBillingRateSyncEnabledExtraKey] = false
		updates[UpstreamBillingGroupSyncEnabledExtraKey] = false
	}
	return s.accountRepo.UpdateExtra(ctx, accountID, updates)
}

type upstreamBillingReply struct {
	body       []byte
	status     int
	retryAfter time.Duration
}

var errBillingUnsupported = errors.New("unsupported")

type upstreamProbeTarget struct {
	apiKey            string
	normalizedBaseURL string
	proxyURL          string
	profile           HTTPUpstreamProfile
	tlsProfile        *tlsfingerprint.Profile
}

func (s *UpstreamBillingProbeService) resolveProbeTarget(account *Account) (upstreamProbeTarget, error) {
	var target upstreamProbeTarget
	if s.accountTestService == nil || s.accountTestService.httpUpstream == nil {
		return target, errors.New("transport_unavailable")
	}
	// 平台放宽后取数直读 credentials：所有 API-key 平台的密钥与自定义上游
	// 统一存放在 credentials.api_key / credentials.base_url。
	apiKey := account.GetCredential("api_key")
	if apiKey == "" {
		return target, errors.New("missing_api_key")
	}
	baseURL := account.GetCredential("base_url")
	if account.RoutesProtocolByInbound() && account.IsAdaptiveAPIProtocol() {
		baseURL = account.GetCNProtocolBaseURL(APIProtocolChatCompletions)
	}
	if account.Platform == PlatformOpenAI {
		if baseURL == "" {
			// 保持官方语义：OpenAI 账号无自定义 base 时探官方域（404 → unsupported）。
			baseURL = "https://api.openai.com"
		}
	} else if upstreamBillingProbeTargetIsOfficialAPI(baseURL) {
		// 其他平台 base_url 为空或指向官方 API 根域（前端创建时会把空值
		// 填成官方默认域，且提供 us-east-1.api.x.ai 等官方区域预设）⇒
		// 必无 /v1/sub2api/billing；不发请求，直接记 unsupported，避免
		// 拿账号 Key 周期性请求官方域的不存在路径。
		return target, errBillingUnsupported
	}
	normalizedBaseURL, err := s.accountTestService.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return target, errors.New("invalid_base_url")
	}
	proxyURL := ""
	if account.ProxyID != nil {
		if account.Proxy == nil {
			return target, errors.New("proxy_unavailable")
		}
		if account.Proxy.ID != *account.ProxyID {
			return target, ErrUpstreamBillingProbeIdentityChanged
		}
		proxyURL = account.Proxy.URL()
	}
	// OpenAI 账号保持官方 openai 传输画像；其他平台探测走默认画像。
	profile := HTTPUpstreamProfileDefault
	if account.Platform == PlatformOpenAI {
		profile = HTTPUpstreamProfileOpenAI
	}
	var tlsProfile *tlsfingerprint.Profile
	if s.accountTestService.tlsFPProfileService != nil {
		tlsProfile = s.accountTestService.tlsFPProfileService.ResolveTLSProfile(account)
	}
	target = upstreamProbeTarget{
		apiKey:            apiKey,
		normalizedBaseURL: normalizedBaseURL,
		proxyURL:          proxyURL,
		profile:           profile,
		tlsProfile:        tlsProfile,
	}
	return target, nil
}

func (s *UpstreamBillingProbeService) doProbeGET(
	ctx context.Context,
	account *Account,
	target upstreamProbeTarget,
	probeURL string,
	maxBodyBytes int64,
	now time.Time,
) (upstreamBillingReply, error) {
	var result upstreamBillingReply
	probeCtx, cancel := context.WithTimeout(ctx, upstreamBillingProbeRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return result, errors.New("request_build_failed")
	}
	reqCtx := WithHTTPUpstreamProfile(req.Context(), target.profile)
	req = req.WithContext(WithHTTPUpstreamRedirectsDisabled(reqCtx))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+target.apiKey)
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	resp, err := s.accountTestService.httpUpstream.DoWithTLS(req, target.proxyURL, account.ID, account.Concurrency, target.tlsProfile)
	if err != nil {
		return result, errors.New("request_failed")
	}
	if resp == nil || resp.Body == nil {
		return result, errors.New("empty_response")
	}
	defer func() { _ = resp.Body.Close() }()
	result.status = resp.StatusCode
	result.retryAfter = retryAfter(resp.Header, now)
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if readErr != nil {
		return result, errors.New("response_read_failed")
	}
	if int64(len(body)) > maxBodyBytes {
		return result, errors.New("response_too_large")
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return result, errBillingUnsupported
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, errors.New("http_error")
	}
	result.body = body
	return result, nil
}

func (s *UpstreamBillingProbeService) fetchBilling(ctx context.Context, account *Account, includeGroup bool, now time.Time) (upstreamBillingReply, error) {
	target, err := s.resolveProbeTarget(account)
	if err != nil {
		return upstreamBillingReply{}, err
	}
	probeURL := buildOpenAIEndpointURL(target.normalizedBaseURL, "/v1/sub2api/billing")
	if includeGroup {
		if parsed, parseErr := url.Parse(probeURL); parseErr == nil {
			query := parsed.Query()
			query.Set("include", "group")
			parsed.RawQuery = query.Encode()
			probeURL = parsed.String()
		}
	}
	return s.doProbeGET(ctx, account, target, probeURL, upstreamBillingProbeMaxBodyBytes, now)
}

func (s *UpstreamBillingProbeService) fetchUpstreamUsage(ctx context.Context, account *Account, now time.Time) (*UpstreamSub2APIUsageData, error) {
	target, err := s.resolveProbeTarget(account)
	if err != nil {
		return nil, err
	}
	probeURL := buildOpenAIEndpointURL(target.normalizedBaseURL, "/v1/usage")
	if parsed, parseErr := url.Parse(probeURL); parseErr == nil {
		query := parsed.Query()
		query.Set("days", "1")
		parsed.RawQuery = query.Encode()
		probeURL = parsed.String()
	}
	reply, err := s.doProbeGET(ctx, account, target, probeURL, upstreamBillingUsageMaxBodyBytes, now)
	if err != nil {
		return nil, err
	}
	return parseUpstreamSub2APIUsageResponse(reply.body, now)
}

// PreviewGroup fetches only the display text for the account editor. It does not persist probe results.
func (s *UpstreamBillingProbeService) PreviewGroup(ctx context.Context, account *Account) (*BillingGroupInfo, error) {
	// Older Antigravity relays store the same static credentials under type "upstream".
	legacyRelay := account != nil && account.Platform == PlatformAntigravity && account.Type == AccountTypeUpstream
	if !isUpstreamBillingProbeAccount(account) && !legacyRelay {
		return nil, ErrUpstreamBillingProbeAccountInvalid
	}
	reply, err := s.fetchBilling(ctx, account, true, s.currentTime())
	if errors.Is(err, errBillingUnsupported) {
		return &BillingGroupInfo{}, nil
	}
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, "UPSTREAM_GROUP_PREVIEW_FAILED", "Could not read group information from the upstream")
	}
	var info struct {
		Object        string `json:"object"`
		SchemaVersion int    `json:"schema_version"`
		BillingScope  string `json:"billing_scope"`
	}
	if json.Unmarshal(reply.body, &info) != nil || info.Object != "sub2api.key_billing" || info.SchemaVersion != 1 || info.BillingScope != "token" {
		return nil, infraerrors.New(http.StatusBadGateway, "UPSTREAM_GROUP_PREVIEW_INVALID", "Invalid upstream billing response")
	}
	group := upstreamBillingGroupInfo(reply.body)
	return &group, nil
}

// Treat each optional text field independently so an invalid field cannot block rate updates.
//
// The text comes from a remote upstream and is written to accounts.name / accounts.notes in the
// same UPDATE as the probe snapshot and the synced rate. Anything PostgreSQL would reject must be
// dropped here: a rejected parameter fails the whole statement, the snapshot is never stored, and
// the account is retried every scheduler tick instead of at its probe interval.
func upstreamBillingGroupInfo(body []byte) BillingGroupInfo {
	text := func(key string, multiline bool) string {
		value := gjson.GetBytes(body, key)
		// gjson returns unescaped strings as raw bytes, so invalid UTF-8 reaches us unchanged
		// even though encoding/json accepted the body. PostgreSQL rejects it (SQLSTATE 22021).
		if value.Type != gjson.String || !utf8.ValidString(value.Str) {
			return ""
		}
		// Trim first: surrounding whitespace (a trailing newline, say) is not a reason to drop the
		// field. Control characters that remain (NUL included, which PostgreSQL text cannot
		// store) have no place in display text. Notes may span lines; the name is a single line.
		trimmed := strings.TrimSpace(value.Str)
		for _, r := range trimmed {
			if unicode.IsControl(r) && (!multiline || (r != '\n' && r != '\r' && r != '\t')) {
				return ""
			}
		}
		return trimmed
	}
	name := text("group_name", false)
	// accounts.name uses Ent MaxLen(100), which counts bytes. A longer name would be accepted by
	// the VARCHAR(100) column but then fail validation on every later Ent update of the account.
	if len(name) > 100 {
		name = ""
	}
	return BillingGroupInfo{Name: name, Description: text("group_description", true)}
}

func (s *UpstreamBillingProbeService) probeLoadedAccount(ctx context.Context, account *Account, intervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	now := s.currentTime().UTC()
	groupSync, _ := account.Extra[UpstreamBillingGroupSyncEnabledExtraKey].(bool)
	includeGroup := groupSync && upstreamBillingProbeEnabled(account)
	reply, err := s.fetchBilling(ctx, account, includeGroup, now)
	if errors.Is(err, ErrUpstreamBillingProbeIdentityChanged) {
		return nil, err
	}
	if err != nil {
		return s.persistProbeFailure(ctx, account, intervalMinutes, now, reply.status, err.Error(), reply.retryAfter)
	}
	data, err := parseUpstreamBillingProbeResponse(reply.body)
	if err != nil {
		return s.persistProbeFailure(ctx, account, intervalMinutes, now, reply.status, "invalid_response", reply.retryAfter)
	}
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	snapshot := &UpstreamBillingProbeSnapshot{
		Status:        UpstreamBillingProbeStatusOK,
		Data:          data,
		ReceivedAt:    probeTimePtr(now),
		FreshUntil:    probeTimePtr(now.Add(2 * time.Duration(intervalMinutes) * time.Minute)),
		LastAttemptAt: now,
		NextProbeAt:   now.Add(nextProbeDelay(intervalMinutes, 0)),
		HTTPStatus:    reply.status,
	}
	if previous != nil {
		snapshot.Usage = previous.Usage
	}
	// 如果该账号之前已经成功拉取过上游 /v1/usage（例如在账号页触发过同步），
	// 则在每次周期/手动倍率探测成功时顺带刷新最新订阅/余额用量与上游池账号窗口，保持数据新鲜；
	// 失败时保留旧快照，不影响倍率探测结果。
	if previous != nil && previous.Usage != nil {
		if usage, usageErr := s.fetchCombinedUpstreamUsage(ctx, account, snapshot, false, now); usageErr == nil && usage != nil {
			snapshot.Usage = usage
		} else if errors.Is(usageErr, ErrUpstreamBillingProbeIdentityChanged) {
			return nil, usageErr
		}
	}
	// 账号级值域与精度只在真要写回时才有影响：只观察上游声明、未开启同步的
	// 账号不因声明值不适配 accounts.rate_multiplier 而被记成探测失败并进入
	// 指数退避——探测本身成功了，原始声明照常存进快照供展示。
	var syncRate *float64
	previousRate := account.BillingRateMultiplier()
	if upstreamBillingRateSyncEnabled(account) {
		if value, valid := upstreamBillingProbeSyncRate(data); valid {
			syncRate = &value
			snapshot.SyncedRateMultiplier = &value
		} else {
			declared, _ := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
			slog.Warn("upstream_billing_rate_sync_rejected",
				"source", "upstream_billing_probe",
				"account_id", account.ID,
				"declared_resolved_rate_multiplier", declared,
				"max_rate_multiplier", upstreamBillingRateSyncMaxMultiplier,
				"current_rate_multiplier", previousRate,
			)
		}
	}
	var group BillingGroupInfo
	if includeGroup {
		group = upstreamBillingGroupInfo(reply.body)
	}
	if err := s.updateSnapshot(ctx, account, snapshot, syncRate, group); err != nil {
		return nil, err
	}
	if syncRate != nil {
		// 写回是后台任务的裸 SQL，不经过管理端路由，因此不会产生 audit_logs 行。
		// old_rate_multiplier 是本次探测开始时读到的值（写回的 CAS 不比对该列）。
		slog.Info("upstream_billing_rate_sync_applied",
			"source", "upstream_billing_probe",
			"account_id", account.ID,
			"old_rate_multiplier", previousRate,
			"new_rate_multiplier", *syncRate,
		)
	}
	return snapshot, nil
}

func (s *UpstreamBillingProbeService) fetchCombinedUpstreamUsage(
	ctx context.Context,
	account *Account,
	baseSnapshot *UpstreamBillingProbeSnapshot,
	forcePoolUsage bool,
	now time.Time,
) (*UpstreamSub2APIUsageData, error) {
	target, err := s.resolveProbeTarget(account)
	if err != nil {
		return nil, err
	}
	usage, usageErr := s.fetchUpstreamUsage(ctx, account, now)
	if errors.Is(usageErr, ErrUpstreamBillingProbeIdentityChanged) {
		return nil, usageErr
	}

	groupID := extractUpstreamGroupIDFromSnapshot(baseSnapshot)
	poolAccounts, resolvedGroupID, poolErr := s.fetchUpstreamPoolAccountsUsage(ctx, account, target, groupID, forcePoolUsage)
	if usage == nil {
		if len(poolAccounts) == 0 {
			return nil, usageErr
		}
		usage = &UpstreamSub2APIUsageData{
			FetchedAt: probeTimePtr(now.UTC()),
		}
	}
	if resolvedGroupID > 0 {
		gid := resolvedGroupID
		usage.PoolGroupID = &gid
	}
	if poolErr != nil {
		usage.PoolError = sanitizeProbeText(poolErr.Error(), 160)
		// Preserve previously observed pool_accounts when transient admin API error occurs.
		if baseSnapshot != nil && baseSnapshot.Usage != nil && len(baseSnapshot.Usage.PoolAccounts) > 0 {
			usage.PoolAccounts = baseSnapshot.Usage.PoolAccounts
		}
	} else if len(poolAccounts) > 0 {
		usage.PoolAccounts = poolAccounts
	}
	return usage, nil
}

func (s *UpstreamBillingProbeService) probeLoadedAccountUsage(ctx context.Context, account *Account, intervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	now := s.currentTime().UTC()
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	usage, err := s.fetchCombinedUpstreamUsage(ctx, account, previous, true, now)
	if errors.Is(err, ErrUpstreamBillingProbeIdentityChanged) {
		return nil, err
	}
	if err != nil {
		if errors.Is(err, errBillingUnsupported) {
			return nil, infraerrors.BadRequest("UPSTREAM_USAGE_UNSUPPORTED", "Upstream does not support /v1/usage")
		}
		return nil, infraerrors.New(http.StatusBadGateway, "UPSTREAM_USAGE_PROBE_FAILED", "Could not fetch usage from the upstream")
	}
	var snapshot *UpstreamBillingProbeSnapshot
	if previous != nil {
		cloned := *previous
		snapshot = &cloned
	} else {
		// 尚未探测过 /v1/sub2api/billing 时，NextProbeAt 置为 now，避免阻塞后续自动倍率探测。
		snapshot = &UpstreamBillingProbeSnapshot{
			Status:        UpstreamBillingProbeStatusOK,
			LastAttemptAt: now,
			NextProbeAt:   now,
			HTTPStatus:    http.StatusOK,
		}
	}
	if usage.PoolGroupID != nil && *usage.PoolGroupID > 0 && snapshot.Data != nil {
		clonedData := mergeMap(nil, snapshot.Data)
		clonedData["group_id"] = *usage.PoolGroupID
		snapshot.Data = clonedData
	}
	snapshot.Usage = usage
	if err := s.updateSnapshot(ctx, account, snapshot, nil, BillingGroupInfo{}); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (s *UpstreamBillingProbeService) persistProbeFailure(
	ctx context.Context,
	account *Account,
	intervalMinutes int,
	now time.Time,
	statusCode int,
	reason string,
	retryAfterDuration time.Duration,
) (*UpstreamBillingProbeSnapshot, error) {
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	failureCount := 1
	if previous != nil {
		failureCount = previous.FailureCount + 1
	}
	status := UpstreamBillingProbeStatusFailed
	delay := nextProbeDelay(intervalMinutes, retryAfterDuration)
	if reason == "unsupported" {
		status = UpstreamBillingProbeStatusUnsupported
		delay = unsupportedProbeDelay(intervalMinutes, retryAfterDuration)
	}
	snapshot := &UpstreamBillingProbeSnapshot{
		Status:        status,
		LastAttemptAt: now,
		NextProbeAt:   now.Add(delay),
		FailureCount:  failureCount,
		HTTPStatus:    statusCode,
		LastError:     reason,
	}
	if previous != nil {
		snapshot.Data = previous.Data
		snapshot.Usage = previous.Usage
		snapshot.ReceivedAt = previous.ReceivedAt
		snapshot.FreshUntil = previous.FreshUntil
		if snapshot.FreshUntil == nil && previous.Status == UpstreamBillingProbeStatusOK && previous.ReceivedAt != nil {
			snapshot.FreshUntil = probeTimePtr(previous.ReceivedAt.Add(2 * time.Duration(intervalMinutes) * time.Minute))
		}
	}
	if err := s.updateSnapshot(ctx, account, snapshot, nil, BillingGroupInfo{}); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (s *UpstreamBillingProbeService) updateSnapshot(
	ctx context.Context,
	account *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
	group BillingGroupInfo,
) error {
	writer, ok := s.accountRepo.(upstreamBillingProbeSnapshotWriter)
	if !ok {
		return ErrUpstreamBillingProbeUnavailable
	}
	return writer.UpdateUpstreamBillingProbeSnapshot(ctx, account, snapshot, rateMultiplier, group)
}

func parseUpstreamBillingProbeResponse(body []byte) (map[string]any, error) {
	var response upstreamBillingProbeResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if response.Object != "sub2api.key_billing" || response.SchemaVersion != 1 || response.BillingScope != "token" {
		return nil, fmt.Errorf("unexpected billing response schema")
	}
	if response.GroupRateMultiplier == nil || response.ResolvedRateMultiplier == nil ||
		response.PeakRateEnabled == nil || response.EffectiveRateMultiplier == nil {
		return nil, fmt.Errorf("incomplete billing response")
	}
	for _, value := range []float64{
		*response.GroupRateMultiplier,
		*response.ResolvedRateMultiplier,
		*response.EffectiveRateMultiplier,
	} {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid billing multiplier")
		}
	}
	if response.UserRateMultiplier != nil && (*response.UserRateMultiplier < 0 || math.IsNaN(*response.UserRateMultiplier) || math.IsInf(*response.UserRateMultiplier, 0)) {
		return nil, fmt.Errorf("invalid user billing multiplier")
	}
	expectedResolved := *response.GroupRateMultiplier
	if response.UserRateMultiplier != nil {
		expectedResolved = *response.UserRateMultiplier
	}
	if !equalBillingMultiplier(*response.ResolvedRateMultiplier, expectedResolved) {
		return nil, fmt.Errorf("inconsistent resolved billing multiplier")
	}
	observedAt, err := time.Parse(time.RFC3339Nano, response.ObservedAt)
	if err != nil || observedAt.IsZero() {
		return nil, fmt.Errorf("invalid observed_at")
	}
	data := map[string]any{
		"object":                    response.Object,
		"schema_version":            response.SchemaVersion,
		"billing_scope":             response.BillingScope,
		"group_rate_multiplier":     *response.GroupRateMultiplier,
		"resolved_rate_multiplier":  *response.ResolvedRateMultiplier,
		"peak_rate_enabled":         *response.PeakRateEnabled,
		"effective_rate_multiplier": *response.EffectiveRateMultiplier,
		"observed_at":               observedAt.UTC().Format(time.RFC3339Nano),
	}
	if response.UserRateMultiplier != nil {
		data["user_rate_multiplier"] = *response.UserRateMultiplier
	}
	if response.GroupID != nil && *response.GroupID > 0 {
		data["group_id"] = *response.GroupID
	}
	if *response.PeakRateEnabled {
		if response.PeakStart == nil || response.PeakEnd == nil || response.Timezone == nil ||
			response.PeakRateMultiplier == nil || response.AppliedPeakMultiplier == nil ||
			*response.PeakStart == "" || *response.PeakEnd == "" || *response.Timezone == "" ||
			*response.PeakRateMultiplier < 0 || *response.AppliedPeakMultiplier < 0 ||
			math.IsNaN(*response.PeakRateMultiplier) || math.IsInf(*response.PeakRateMultiplier, 0) ||
			math.IsNaN(*response.AppliedPeakMultiplier) || math.IsInf(*response.AppliedPeakMultiplier, 0) {
			return nil, fmt.Errorf("incomplete peak billing response")
		}
		data["peak_start"] = *response.PeakStart
		data["peak_end"] = *response.PeakEnd
		data["peak_rate_multiplier"] = *response.PeakRateMultiplier
		data["applied_peak_multiplier"] = *response.AppliedPeakMultiplier
		data["timezone"] = *response.Timezone
	}
	appliedPeak, ok := upstreamBillingPeakMultiplierAt(data, observedAt)
	if !ok {
		return nil, fmt.Errorf("invalid peak billing response")
	}
	if response.PeakRateEnabled != nil && *response.PeakRateEnabled {
		if !equalBillingMultiplier(*response.AppliedPeakMultiplier, appliedPeak) {
			return nil, fmt.Errorf("inconsistent applied peak multiplier")
		}
	} else if response.AppliedPeakMultiplier != nil && !equalBillingMultiplier(*response.AppliedPeakMultiplier, 1) {
		return nil, fmt.Errorf("inconsistent applied peak multiplier")
	}
	if !equalBillingMultiplier(*response.EffectiveRateMultiplier, *response.ResolvedRateMultiplier*appliedPeak) {
		return nil, fmt.Errorf("inconsistent effective billing multiplier")
	}
	return data, nil
}

type upstreamSub2APIUsageRawResponse struct {
	Mode      string   `json:"mode"`
	PlanName  string   `json:"planName"`
	Unit      string   `json:"unit"`
	Status    string   `json:"status"`
	Remaining *float64 `json:"remaining"`
	Balance   *float64 `json:"balance"`
	ExpiresAt *string  `json:"expires_at"`
	Quota     *struct {
		Limit     *float64 `json:"limit"`
		Used      *float64 `json:"used"`
		Remaining *float64 `json:"remaining"`
		Unit      string   `json:"unit"`
	} `json:"quota"`
	RateLimits []struct {
		Window      string   `json:"window"`
		Limit       *float64 `json:"limit"`
		Used        *float64 `json:"used"`
		Remaining   *float64 `json:"remaining"`
		WindowStart *string  `json:"window_start"`
		ResetAt     *string  `json:"reset_at"`
	} `json:"rate_limits"`
	Subscription *struct {
		DailyUsageUSD     *float64 `json:"daily_usage_usd"`
		WeeklyUsageUSD    *float64 `json:"weekly_usage_usd"`
		MonthlyUsageUSD   *float64 `json:"monthly_usage_usd"`
		DailyLimitUSD     *float64 `json:"daily_limit_usd"`
		WeeklyLimitUSD    *float64 `json:"weekly_limit_usd"`
		MonthlyLimitUSD   *float64 `json:"monthly_limit_usd"`
		WeeklyWindowStart *string  `json:"weekly_window_start"`
		ExpiresAt         *string  `json:"expires_at"`
	} `json:"subscription"`
}

func sanitizeProbeText(raw string, maxBytes int) string {
	if !utf8.ValidString(raw) {
		return ""
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return ""
		}
	}
	if maxBytes > 0 && len(trimmed) > maxBytes {
		return ""
	}
	return trimmed
}

func isValidFiniteNumber(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0)
}

func isValidNonNegativeNumber(v *float64) bool {
	return isValidFiniteNumber(v) && *v >= 0
}

func parseOptionalRFC3339(raw *string) *time.Time {
	if raw == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil || parsed.IsZero() {
		return nil
	}
	utc := parsed.UTC()
	return &utc
}

func parseUpstreamSub2APIUsageResponse(body []byte, now time.Time) (*UpstreamSub2APIUsageData, error) {
	var raw upstreamSub2APIUsageRawResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	mode := sanitizeProbeText(raw.Mode, 32)
	if mode != "" && mode != "unrestricted" && mode != "quota_limited" {
		return nil, fmt.Errorf("unexpected usage mode")
	}

	out := &UpstreamSub2APIUsageData{
		Mode:      mode,
		PlanName:  sanitizeProbeText(raw.PlanName, 128),
		Unit:      sanitizeProbeText(raw.Unit, 16),
		Status:    sanitizeProbeText(raw.Status, 32),
		ExpiresAt: parseOptionalRFC3339(raw.ExpiresAt),
		FetchedAt: probeTimePtr(now.UTC()),
	}
	hasSignal := false

	if isValidFiniteNumber(raw.Remaining) {
		val := *raw.Remaining
		out.Remaining = &val
		hasSignal = true
	}
	if isValidFiniteNumber(raw.Balance) {
		val := *raw.Balance
		out.Balance = &val
		hasSignal = true
	}

	if raw.Subscription != nil {
		sub := &UpstreamSub2APISubscription{
			WeeklyWindowStart: parseOptionalRFC3339(raw.Subscription.WeeklyWindowStart),
			ExpiresAt:         parseOptionalRFC3339(raw.Subscription.ExpiresAt),
		}
		if isValidNonNegativeNumber(raw.Subscription.DailyUsageUSD) {
			sub.DailyUsageUSD = *raw.Subscription.DailyUsageUSD
		}
		if isValidNonNegativeNumber(raw.Subscription.WeeklyUsageUSD) {
			sub.WeeklyUsageUSD = *raw.Subscription.WeeklyUsageUSD
		}
		if isValidNonNegativeNumber(raw.Subscription.MonthlyUsageUSD) {
			sub.MonthlyUsageUSD = *raw.Subscription.MonthlyUsageUSD
		}
		if isValidNonNegativeNumber(raw.Subscription.DailyLimitUSD) && *raw.Subscription.DailyLimitUSD > 0 {
			val := *raw.Subscription.DailyLimitUSD
			sub.DailyLimitUSD = &val
		}
		if isValidNonNegativeNumber(raw.Subscription.WeeklyLimitUSD) && *raw.Subscription.WeeklyLimitUSD > 0 {
			val := *raw.Subscription.WeeklyLimitUSD
			sub.WeeklyLimitUSD = &val
		}
		if isValidNonNegativeNumber(raw.Subscription.MonthlyLimitUSD) && *raw.Subscription.MonthlyLimitUSD > 0 {
			val := *raw.Subscription.MonthlyLimitUSD
			sub.MonthlyLimitUSD = &val
		}
		out.Subscription = sub
		hasSignal = true
	}

	if raw.Quota != nil && isValidNonNegativeNumber(raw.Quota.Limit) && *raw.Quota.Limit > 0 {
		used := 0.0
		if isValidNonNegativeNumber(raw.Quota.Used) {
			used = *raw.Quota.Used
		}
		remaining := math.Max(0, *raw.Quota.Limit-used)
		if isValidFiniteNumber(raw.Quota.Remaining) && *raw.Quota.Remaining >= 0 {
			remaining = *raw.Quota.Remaining
		}
		out.Quota = &UpstreamSub2APIQuotaUsage{
			Limit:     *raw.Quota.Limit,
			Used:      used,
			Remaining: remaining,
			Unit:      sanitizeProbeText(raw.Quota.Unit, 16),
		}
		hasSignal = true
	}

	if len(raw.RateLimits) > 0 {
		limitCount := len(raw.RateLimits)
		if limitCount > 8 {
			limitCount = 8
		}
		windows := make([]UpstreamSub2APIRateLimitWindow, 0, limitCount)
		for _, item := range raw.RateLimits[:limitCount] {
			window := sanitizeProbeText(item.Window, 16)
			if window == "" || !isValidNonNegativeNumber(item.Limit) || *item.Limit <= 0 {
				continue
			}
			used := 0.0
			if isValidNonNegativeNumber(item.Used) {
				used = *item.Used
			}
			remaining := math.Max(0, *item.Limit-used)
			if isValidFiniteNumber(item.Remaining) && *item.Remaining >= 0 {
				remaining = *item.Remaining
			}
			windows = append(windows, UpstreamSub2APIRateLimitWindow{
				Window:      window,
				Limit:       *item.Limit,
				Used:        used,
				Remaining:   remaining,
				WindowStart: parseOptionalRFC3339(item.WindowStart),
				ResetAt:     parseOptionalRFC3339(item.ResetAt),
			})
		}
		if len(windows) > 0 {
			out.RateLimits = windows
			hasSignal = true
		}
	}

	if !hasSignal {
		return nil, fmt.Errorf("empty upstream usage payload")
	}
	return out, nil
}

func upstreamBillingRateAt(data map[string]any, now time.Time) (float64, bool) {
	if scope, _ := data["billing_scope"].(string); scope != "token" {
		return 0, false
	}
	base, ok := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
	if !ok || base < 0 || math.IsNaN(base) || math.IsInf(base, 0) {
		return 0, false
	}
	appliedPeak, ok := upstreamBillingPeakMultiplierAt(data, now)
	if !ok {
		return 0, false
	}
	base *= appliedPeak
	if math.IsNaN(base) || math.IsInf(base, 0) {
		return 0, false
	}
	return base, true
}

// upstreamBillingProbeSyncRate converts the declared multiplier into the value
// the automatic write-back may store in accounts.rate_multiplier, at the
// precision that column supports (DECIMAL(10,4)).
//
// It reads resolved_rate_multiplier, not effective_rate_multiplier: the
// effective value folds in the peak coefficient that happened to apply at the
// instant of the probe, so writing it would freeze one probe cycle's peak (or
// off-peak) factor into a static column, while display and scheduling
// recompute the peak factor for the current time through upstreamBillingRateAt.
//
// The accepted range is deliberately narrower than the column:
//   - 0 is rejected. accountCost multiplies the request cost by this value, so
//     an upstream-declared 0 would stop quota_used from ever growing and every
//     admin-configured account quota and cost alert would silently stop
//     working. Admins may still set 0 by hand; only the automatic path refuses.
//   - anything above upstreamBillingRateSyncMaxMultiplier is rejected.
//
// A rejected declaration leaves the current multiplier untouched; the probe
// still records an OK snapshot carrying the raw declaration for display.
func upstreamBillingProbeSyncRate(data map[string]any) (float64, bool) {
	value, ok := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	rounded := math.Round(value*upstreamBillingProbeAccountRateScale) / upstreamBillingProbeAccountRateScale
	if rounded <= 0 || rounded > upstreamBillingRateSyncMaxMultiplier {
		return 0, false
	}
	return rounded, true
}

func upstreamBillingPeakMultiplierAt(data map[string]any, now time.Time) (float64, bool) {
	peakEnabled, ok := data["peak_rate_enabled"].(bool)
	if !ok {
		return 0, false
	}
	if !peakEnabled {
		return 1, true
	}

	start, startOK := data["peak_start"].(string)
	end, endOK := data["peak_end"].(string)
	timezoneName, timezoneOK := data["timezone"].(string)
	peakMultiplier, multiplierOK := resolveAccountExtraNumber(data, "peak_rate_multiplier")
	startMinute, validStart := parseMinutes(start)
	endMinute, validEnd := parseMinutes(end)
	if !startOK || !endOK || !timezoneOK || !multiplierOK || !validStart || !validEnd ||
		startMinute >= endMinute || peakMultiplier < 0 || math.IsNaN(peakMultiplier) || math.IsInf(peakMultiplier, 0) {
		return 0, false
	}
	location, err := time.LoadLocation(timezoneName)
	if err != nil {
		return 0, false
	}

	local := now.In(location)
	minute := local.Hour()*60 + local.Minute()
	if minute >= startMinute && minute < endMinute {
		return peakMultiplier, true
	}
	return 1, true
}

func equalBillingMultiplier(left, right float64) bool {
	if math.IsNaN(left) || math.IsNaN(right) || math.IsInf(left, 0) || math.IsInf(right, 0) {
		return false
	}
	scale := math.Max(1, math.Max(math.Abs(left), math.Abs(right)))
	return math.Abs(left-right) <= 1e-9*scale
}

func decodeUpstreamBillingProbeSnapshot(extra map[string]any) *UpstreamBillingProbeSnapshot {
	if extra == nil {
		return nil
	}
	value, ok := extra[UpstreamBillingProbeExtraKey]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var snapshot UpstreamBillingProbeSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.Status == "" {
		return nil
	}
	if snapshot.Status != UpstreamBillingProbeStatusOK &&
		snapshot.Status != UpstreamBillingProbeStatusUnsupported &&
		snapshot.Status != UpstreamBillingProbeStatusFailed {
		return nil
	}
	return &snapshot
}

// IsUpstreamBillingProbeIdentity reports whether an account identity may opt
// in to the upstream billing probe. `/v1/sub2api/billing` is a key-scoped
// sub2api convention shared by the supported API-key platforms (including the
// CN providers, whose official-domain accounts are short-circuited to
// "unsupported" by upstreamBillingProbeTargetIsOfficialAPI).
// Non-sub2api upstreams return 404 and the snapshot records "unsupported".
// Only AccountTypeAPIKey is in scope. OAuth/Bedrock hold no static API key to
// present at all; AccountTypeUpstream (antigravity relay accounts) does carry
// a base_url plus a static api_key, but it is deliberately left out of the
// current supported set. New antigravity relay accounts are created with
// type=apikey by the admin form, so only pre-existing type=upstream rows
// cannot turn the probe on.
func IsUpstreamBillingProbeIdentity(platform, accountType string) bool {
	return accountType == AccountTypeAPIKey && domain.IsConcretePlatform(platform)
}

func isUpstreamBillingProbeAccount(account *Account) bool {
	return account != nil && IsUpstreamBillingProbeIdentity(account.Platform, account.Type)
}

// upstreamBillingProbeOfficialAPIDomains lists the root domains of official
// provider APIs. The create form fills empty base_url values with official
// defaults (and offers official regional presets like us-east-1.api.x.ai),
// so probing them would send the account key to an official API path that
// cannot exist. Matching is by registrable root domain — exact host or any
// subdomain, after stripping the port and a trailing DNS dot — because no
// third-party sub2api relay can live under these domains, while custom
// relays (the only targets that can answer /v1/sub2api/billing) always do
// probe. OpenAI-platform accounts never reach this check: they keep the
// upstream-official behavior of probing api.openai.com.
// ollama.com is a first-class configuration here (it is the official Ollama
// Cloud API base: platform ollama_cloud accounts use https://ollama.com/v1,
// and legacy openai/anthropic-platform accounts may still point at the same
// host), and it is an official provider API just like the rest, so it belongs
// on this list.
// CN provider domains (moonshot.cn / kimi.com / bigmodel.cn / deepseek.com)
// serve the same role: official APIs that can never host /v1/sub2api/billing,
// so their accounts short-circuit to "unsupported" without a request.
var upstreamBillingProbeOfficialAPIDomains = []string{
	"anthropic.com",
	"googleapis.com",
	"x.ai",
	"grok.com",
	"openai.com",
	"ollama.com",
	"moonshot.cn",
	"kimi.com",
	"bigmodel.cn",
	"deepseek.com",
	"opencode.ai",
	"typesafe.ai",
	"commandcode.ai",
	"cline.bot",
}

func upstreamBillingProbeTargetIsOfficialAPI(baseURL string) bool {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return true
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return true
	}
	for _, domain := range upstreamBillingProbeOfficialAPIDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func upstreamBillingProbeEnabled(account *Account) bool {
	if account == nil || account.Extra == nil {
		return false
	}
	enabled, ok := account.Extra[UpstreamBillingProbeEnabledExtraKey].(bool)
	return ok && enabled
}

// upstreamBillingRateSyncEnabled is the probe-side pre-filter deciding whether
// a rate is even proposed for write-back. It is a necessary condition, not the
// authority: the repository CAS re-checks both switches against the row it
// updates, so a switch flipped between load and write can never sneak a rate in.
func upstreamBillingRateSyncEnabled(account *Account) bool {
	if account == nil || account.Extra == nil {
		return false
	}
	enabled, ok := account.Extra[UpstreamBillingRateSyncEnabledExtraKey].(bool)
	return ok && enabled && upstreamBillingProbeEnabled(account)
}

func (s *UpstreamBillingProbeService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func nextProbeDelay(intervalMinutes int, retryAfterDuration time.Duration) time.Duration {
	if retryAfterDuration < 0 {
		retryAfterDuration = 0
	}
	if retryAfterDuration > upstreamBillingProbeMaxDelay {
		retryAfterDuration = upstreamBillingProbeMaxDelay
	}
	interval := time.Duration(intervalMinutes) * time.Minute
	if interval < upstreamBillingProbeMinIntervalMinutes*time.Minute {
		interval = upstreamBillingProbeMinIntervalMinutes * time.Minute
	}
	if interval > upstreamBillingProbeMaxDelay {
		interval = upstreamBillingProbeMaxDelay
	}
	jitterRange := interval / 5
	if jitterRange > 5*time.Minute {
		jitterRange = 5 * time.Minute
	}
	if jitterRange > 0 {
		interval += time.Duration(rand.Int64N(int64(jitterRange)*2+1)) - jitterRange
	}
	if retryAfterDuration > interval {
		// Retry-After is an explicit upstream instruction; honor it over the
		// local backoff interval, clamped to the same 24h ceiling.
		return retryAfterDuration
	}
	if interval > upstreamBillingProbeMaxDelay {
		return upstreamBillingProbeMaxDelay
	}
	return interval
}

// unsupportedProbeDelay 拉长 unsupported 账号的重探间隔，让无效候选自然退出
// 热队列，不再和真正接入 sub2api 的中转账号抢每周期的探测名额。
// 仍按 upstreamBillingProbeMaxDelay 封顶，保证上游后来接入 sub2api 时最迟一天
// 内会被重新发现；base 本身亦受 24h 封顶保护。
func unsupportedProbeDelay(intervalMinutes int, retryAfterDuration time.Duration) time.Duration {
	base := nextProbeDelay(intervalMinutes, retryAfterDuration)
	if base >= upstreamBillingProbeMaxDelay {
		return base
	}
	stretched := base * upstreamBillingProbeUnsupportedDelayFactor
	if stretched > upstreamBillingProbeMaxDelay {
		return upstreamBillingProbeMaxDelay
	}
	return stretched
}

func retryAfter(header http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		if delay := at.Sub(now); delay > 0 {
			return delay
		}
	}
	return 0
}

func probeTimePtr(value time.Time) *time.Time {
	return &value
}

func safeProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrUpstreamBillingProbeAccountInvalid) {
		return ErrUpstreamBillingProbeAccountInvalid.Error()
	}
	if errors.Is(err, ErrUpstreamBillingProbeUnavailable) {
		return ErrUpstreamBillingProbeUnavailable.Error()
	}
	return "probe_failed"
}
