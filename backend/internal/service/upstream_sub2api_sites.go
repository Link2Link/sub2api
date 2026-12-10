package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	upstreamSub2APISiteMaxCount      = 50
	upstreamSub2APIAdminMaxBodyBytes = 2 * 1024 * 1024
	upstreamSub2APIMaxPoolAccounts   = 20
	upstreamSub2APIAdminPageSize     = 100
)

// UpstreamSub2APISiteConfig is the persisted site-level Admin API Key record.
// AdminAPIKeyEncrypted stores AES-GCM ciphertext when an encryptor is configured.
type UpstreamSub2APISiteConfig struct {
	Origin               string    `json:"origin"`
	Name                 string    `json:"name,omitempty"`
	AdminAPIKeyEncrypted string    `json:"admin_api_key_encrypted,omitempty"`
	AdminAPIKeyMasked    string    `json:"admin_api_key_masked,omitempty"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// UpstreamSub2APISiteView is the redacted view returned to the admin settings UI.
type UpstreamSub2APISiteView struct {
	Origin            string    `json:"origin"`
	Name              string    `json:"name,omitempty"`
	HasAdminAPIKey    bool      `json:"has_admin_api_key"`
	AdminAPIKeyMasked string    `json:"admin_api_key_masked,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// UpstreamSub2APISiteUpsertInput is the payload for creating/updating a site Admin Key.
type UpstreamSub2APISiteUpsertInput struct {
	BaseURL     string `json:"base_url"`
	Name        string `json:"name,omitempty"`
	AdminAPIKey string `json:"admin_api_key,omitempty"`
}

// UpstreamSub2APIWindowUsage is a compact 5h / 7d / 7d S / 7d F window reading.
type UpstreamSub2APIWindowUsage struct {
	Utilization float64    `json:"utilization"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

// UpstreamSub2APIPoolAccountUsage is a sanitized view of one upstream Sub2API
// pool account's subscription usage windows.
type UpstreamSub2APIPoolAccountUsage struct {
	AccountID        int64                       `json:"account_id"`
	Name             string                      `json:"name"`
	Platform         string                      `json:"platform,omitempty"`
	Type             string                      `json:"type,omitempty"`
	Status           string                      `json:"status,omitempty"`
	Schedulable      bool                        `json:"schedulable"`
	UnavailableUntil *time.Time                  `json:"unavailable_until,omitempty"`
	FiveHour         *UpstreamSub2APIWindowUsage `json:"five_hour,omitempty"`
	SevenDay         *UpstreamSub2APIWindowUsage `json:"seven_day,omitempty"`
	SevenDaySonnet   *UpstreamSub2APIWindowUsage `json:"seven_day_sonnet,omitempty"`
	SevenDayFable    *UpstreamSub2APIWindowUsage `json:"seven_day_fable,omitempty"`
	ThirtyDay        *UpstreamSub2APIWindowUsage `json:"thirty_day,omitempty"`
	Error            string                      `json:"error,omitempty"`
}

// normalizeUpstreamSub2APISiteOrigin canonicalizes a base URL to `scheme://host[:port]`
// (dropping default ports :80/:443 and any path/query/fragment).
func normalizeUpstreamSub2APISiteOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("base_url is required")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid base_url")
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("base_url must use http or https")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(parsed.Hostname()), "."))
	if host == "" {
		return "", fmt.Errorf("invalid base_url host")
	}
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return fmt.Sprintf("%s://%s:%s", scheme, host, port), nil
	}
	return fmt.Sprintf("%s://%s", scheme, host), nil
}

func maskUpstreamAdminAPIKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= 10 {
		return strings.Repeat("*", len(runes))
	}
	return string(runes[:6]) + "…" + string(runes[len(runes)-4:])
}

func (s *UpstreamBillingProbeService) loadSiteConfigs(ctx context.Context) ([]UpstreamSub2APISiteConfig, error) {
	if s == nil || s.settingService == nil || s.settingService.settingRepo == nil {
		return []UpstreamSub2APISiteConfig{}, nil
	}
	raw, err := s.settingService.settingRepo.GetValue(ctx, SettingKeyUpstreamSub2APISites)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return []UpstreamSub2APISiteConfig{}, nil
		}
		return nil, fmt.Errorf("get upstream sub2api sites: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return []UpstreamSub2APISiteConfig{}, nil
	}
	var sites []UpstreamSub2APISiteConfig
	if err := json.Unmarshal([]byte(raw), &sites); err != nil {
		return nil, fmt.Errorf("parse upstream sub2api sites: %w", err)
	}
	return sites, nil
}

func (s *UpstreamBillingProbeService) saveSiteConfigs(ctx context.Context, sites []UpstreamSub2APISiteConfig) error {
	if s == nil || s.settingService == nil || s.settingService.settingRepo == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	sort.Slice(sites, func(i, j int) bool {
		return sites[i].Origin < sites[j].Origin
	})
	encoded, err := json.Marshal(sites)
	if err != nil {
		return fmt.Errorf("marshal upstream sub2api sites: %w", err)
	}
	return s.settingService.settingRepo.Set(ctx, SettingKeyUpstreamSub2APISites, string(encoded))
}

// ListUpstreamSites returns all configured upstream Sub2API sites (with redacted admin keys).
func (s *UpstreamBillingProbeService) ListUpstreamSites(ctx context.Context) ([]UpstreamSub2APISiteView, error) {
	sites, err := s.loadSiteConfigs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]UpstreamSub2APISiteView, 0, len(sites))
	for _, site := range sites {
		out = append(out, UpstreamSub2APISiteView{
			Origin:            site.Origin,
			Name:              site.Name,
			HasAdminAPIKey:    strings.TrimSpace(site.AdminAPIKeyEncrypted) != "",
			AdminAPIKeyMasked: site.AdminAPIKeyMasked,
			UpdatedAt:         site.UpdatedAt,
		})
	}
	return out, nil
}

// UpsertUpstreamSite creates or updates an upstream Sub2API site Admin API Key entry.
func (s *UpstreamBillingProbeService) UpsertUpstreamSite(ctx context.Context, input UpstreamSub2APISiteUpsertInput) (*UpstreamSub2APISiteView, error) {
	if s == nil || s.settingService == nil || s.settingService.settingRepo == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	origin, err := normalizeUpstreamSub2APISiteOrigin(input.BaseURL)
	if err != nil {
		return nil, infraerrors.BadRequest("INVALID_UPSTREAM_SITE_URL", err.Error())
	}
	if s.accountTestService != nil {
		if _, err := s.accountTestService.validateUpstreamBaseURL(origin); err != nil {
			return nil, infraerrors.BadRequest("INVALID_UPSTREAM_SITE_URL", "invalid or disallowed upstream site URL")
		}
	}
	name := sanitizeProbeText(input.Name, 100)
	adminKey := strings.TrimSpace(input.AdminAPIKey)

	sites, err := s.loadSiteConfigs(ctx)
	if err != nil {
		return nil, err
	}
	now := s.currentTime().UTC()

	idx := -1
	for i := range sites {
		if sites[i].Origin == origin {
			idx = i
			break
		}
	}
	if idx < 0 {
		if len(sites) >= upstreamSub2APISiteMaxCount {
			return nil, infraerrors.BadRequest("UPSTREAM_SITE_LIMIT_REACHED", "too many upstream Sub2API sites configured")
		}
		if adminKey == "" {
			return nil, infraerrors.BadRequest("UPSTREAM_SITE_KEY_REQUIRED", "admin_api_key is required")
		}
	}

	var encrypted string
	var masked string
	if adminKey != "" {
		if len(adminKey) > 512 {
			return nil, infraerrors.BadRequest("INVALID_UPSTREAM_SITE_KEY", "admin_api_key is too long")
		}
		if s.encryptor == nil {
			return nil, infraerrors.ServiceUnavailable("UPSTREAM_SITE_ENCRYPTOR_UNAVAILABLE", "encryption key is not configured")
		}
		enc, encErr := s.encryptor.Encrypt(adminKey)
		if encErr != nil {
			return nil, fmt.Errorf("encrypt upstream site admin api key: %w", encErr)
		}
		encrypted = enc
		masked = maskUpstreamAdminAPIKey(adminKey)
	}

	if idx >= 0 {
		sites[idx].Name = name
		if encrypted != "" {
			sites[idx].AdminAPIKeyEncrypted = encrypted
			sites[idx].AdminAPIKeyMasked = masked
		}
		sites[idx].UpdatedAt = now
	} else {
		sites = append(sites, UpstreamSub2APISiteConfig{
			Origin:               origin,
			Name:                 name,
			AdminAPIKeyEncrypted: encrypted,
			AdminAPIKeyMasked:    masked,
			UpdatedAt:            now,
		})
		idx = len(sites) - 1
	}

	if err := s.saveSiteConfigs(ctx, sites); err != nil {
		return nil, err
	}
	saved := sites[idx]
	return &UpstreamSub2APISiteView{
		Origin:            saved.Origin,
		Name:              saved.Name,
		HasAdminAPIKey:    strings.TrimSpace(saved.AdminAPIKeyEncrypted) != "",
		AdminAPIKeyMasked: saved.AdminAPIKeyMasked,
		UpdatedAt:         saved.UpdatedAt,
	}, nil
}

// DeleteUpstreamSite removes an upstream Sub2API site configuration by URL or origin.
func (s *UpstreamBillingProbeService) DeleteUpstreamSite(ctx context.Context, rawOrigin string) error {
	if s == nil || s.settingService == nil || s.settingService.settingRepo == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	origin, err := normalizeUpstreamSub2APISiteOrigin(rawOrigin)
	if err != nil {
		return infraerrors.BadRequest("INVALID_UPSTREAM_SITE_URL", err.Error())
	}
	sites, err := s.loadSiteConfigs(ctx)
	if err != nil {
		return err
	}
	filtered := make([]UpstreamSub2APISiteConfig, 0, len(sites))
	for _, site := range sites {
		if site.Origin == origin {
			continue
		}
		filtered = append(filtered, site)
	}
	return s.saveSiteConfigs(ctx, filtered)
}

func (s *UpstreamBillingProbeService) lookupSiteAdminAPIKey(ctx context.Context, baseURL string) (origin string, adminKey string, ok bool) {
	if s == nil || s.encryptor == nil {
		return "", "", false
	}
	origin, err := normalizeUpstreamSub2APISiteOrigin(baseURL)
	if err != nil {
		return "", "", false
	}
	sites, err := s.loadSiteConfigs(ctx)
	if err != nil {
		return "", "", false
	}
	for _, site := range sites {
		if site.Origin != origin || strings.TrimSpace(site.AdminAPIKeyEncrypted) == "" {
			continue
		}
		plain, decErr := s.encryptor.Decrypt(site.AdminAPIKeyEncrypted)
		if decErr != nil || strings.TrimSpace(plain) == "" {
			return origin, "", false
		}
		return origin, strings.TrimSpace(plain), true
	}
	return origin, "", false
}

func (s *UpstreamBillingProbeService) doAdminAPIRequest(
	ctx context.Context,
	account *Account,
	target upstreamProbeTarget,
	method string,
	endpointURL string,
	adminKey string,
	body []byte,
) ([]byte, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, upstreamBillingProbeRequestTimeout)
	defer cancel()
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, endpointURL, bodyReader)
	if err != nil {
		return nil, 0, errors.New("request_build_failed")
	}
	req = req.WithContext(WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileDefault)))
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("x-api-key", adminKey)
	resp, err := s.accountTestService.httpUpstream.DoWithTLS(req, target.proxyURL, account.ID, account.Concurrency, target.tlsProfile)
	if err != nil {
		return nil, 0, errors.New("request_failed")
	}
	if resp == nil || resp.Body == nil {
		return nil, 0, errors.New("empty_response")
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, upstreamSub2APIAdminMaxBodyBytes+1))
	if readErr != nil {
		return nil, resp.StatusCode, errors.New("response_read_failed")
	}
	if int64(len(respBody)) > upstreamSub2APIAdminMaxBodyBytes {
		return nil, resp.StatusCode, errors.New("response_too_large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBody, resp.StatusCode, fmt.Errorf("admin_api_http_%d", resp.StatusCode)
	}
	return respBody, resp.StatusCode, nil
}

type upstreamAdminAccountItem struct {
	ID                     int64          `json:"id"`
	Name                   string         `json:"name"`
	Platform               string         `json:"platform"`
	Type                   string         `json:"type"`
	Status                 string         `json:"status"`
	Schedulable            bool           `json:"schedulable"`
	RateLimitResetAt       *string        `json:"rate_limit_reset_at"`
	OverloadUntil          *string        `json:"overload_until"`
	TempUnschedulableUntil *string        `json:"temp_unschedulable_until"`
	Extra                  map[string]any `json:"extra"`
}

type upstreamAdminAccountListEnvelope struct {
	Data struct {
		Items []upstreamAdminAccountItem `json:"items"`
		Total int64                      `json:"total"`
	} `json:"data"`
}

type upstreamAdminBatchUsageEnvelope struct {
	Data struct {
		Usage  map[string]upstreamAdminAccountUsageInfo `json:"usage"`
		Errors map[string]string                        `json:"errors"`
	} `json:"data"`
}

type upstreamAdminUsageProgress struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    *string `json:"resets_at"`
}

type upstreamAdminAccountUsageInfo struct {
	FiveHour       *upstreamAdminUsageProgress `json:"five_hour"`
	SevenDay       *upstreamAdminUsageProgress `json:"seven_day"`
	SevenDaySonnet *upstreamAdminUsageProgress `json:"seven_day_sonnet"`
	SevenDayFable  *upstreamAdminUsageProgress `json:"seven_day_fable"`
	ThirtyDay      *upstreamAdminUsageProgress `json:"thirty_day"`
	Error          string                      `json:"error"`
}

func convertAdminUsageProgress(src *upstreamAdminUsageProgress) *UpstreamSub2APIWindowUsage {
	if src == nil || math.IsNaN(src.Utilization) || math.IsInf(src.Utilization, 0) || src.Utilization < 0 {
		return nil
	}
	return &UpstreamSub2APIWindowUsage{
		Utilization: src.Utilization,
		ResetsAt:    parseOptionalRFC3339(src.ResetsAt),
	}
}

func extractUpstreamGroupIDFromSnapshot(snapshot *UpstreamBillingProbeSnapshot) int64 {
	if snapshot == nil || snapshot.Data == nil {
		return 0
	}
	val, ok := resolveAccountExtraNumber(snapshot.Data, "group_id")
	if !ok || val <= 0 || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0
	}
	return int64(math.Round(val))
}

func upstreamPoolAccountSupportsWindowUsage(item upstreamAdminAccountItem) bool {
	if item.Type == AccountTypeOAuth || item.Type == AccountTypeSetupToken {
		return true
	}
	return false
}

// fetchUpstreamPoolAccountsUsage queries the upstream Sub2API's admin API using
// the configured site-level read-only Admin API Key. It resolves upstream pool
// accounts by group_id (from /v1/sub2api/billing) and falls back to exact name
// matching against account.Name when group_id is unavailable (e.g. older VPS2).
func (s *UpstreamBillingProbeService) fetchUpstreamPoolAccountsUsage(
	ctx context.Context,
	account *Account,
	target upstreamProbeTarget,
	groupID int64,
	forceUsage bool,
) ([]UpstreamSub2APIPoolAccountUsage, int64, error) {
	origin, adminKey, hasKey := s.lookupSiteAdminAPIKey(ctx, target.normalizedBaseURL)
	if !hasKey {
		return nil, 0, nil
	}

	// If billing snapshot didn't have group_id yet, try fetching /v1/sub2api/billing once.
	if groupID <= 0 {
		if reply, err := s.fetchBilling(ctx, account, false, s.currentTime().UTC()); err == nil {
			if parsed, parseErr := parseUpstreamBillingProbeResponse(reply.body); parseErr == nil {
				if val, ok := resolveAccountExtraNumber(parsed, "group_id"); ok && val > 0 {
					groupID = int64(math.Round(val))
				}
			}
		}
	}

	listQuery := url.Values{}
	listQuery.Set("page", "1")
	listQuery.Set("page_size", strconv.Itoa(upstreamSub2APIAdminPageSize))
	listQuery.Set("lite", "true")
	matchedByGroup := false
	if groupID > 0 {
		listQuery.Set("group", strconv.FormatInt(groupID, 10))
		matchedByGroup = true
	} else if trimmedName := strings.TrimSpace(account.Name); trimmedName != "" {
		listQuery.Set("search", trimmedName)
	} else {
		return nil, 0, nil
	}

	listURL := origin + "/api/v1/admin/accounts?" + listQuery.Encode()
	listBody, _, err := s.doAdminAPIRequest(ctx, account, target, http.MethodGet, listURL, adminKey, nil)
	if err != nil {
		return nil, 0, err
	}
	var listResp upstreamAdminAccountListEnvelope
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		return nil, 0, fmt.Errorf("parse upstream admin accounts: %w", err)
	}

	candidates := listResp.Data.Items
	if !matchedByGroup {
		// Fallback search by name: keep only exact case-insensitive name match to avoid
		// leaking unrelated accounts into this row.
		wantName := strings.ToLower(strings.TrimSpace(account.Name))
		exact := make([]upstreamAdminAccountItem, 0, 1)
		for _, item := range candidates {
			if strings.ToLower(strings.TrimSpace(item.Name)) == wantName {
				exact = append(exact, item)
			}
		}
		candidates = exact
	}

	if len(candidates) == 0 {
		return []UpstreamSub2APIPoolAccountUsage{}, groupID, nil
	}

	// Keep OAuth / SetupToken subscription accounts first; cap to avoid bloating extra JSONB.
	ordered := make([]upstreamAdminAccountItem, 0, len(candidates))
	for _, item := range candidates {
		if upstreamPoolAccountSupportsWindowUsage(item) {
			ordered = append(ordered, item)
		}
	}
	if len(ordered) == 0 {
		return []UpstreamSub2APIPoolAccountUsage{}, groupID, nil
	}
	if len(ordered) > upstreamSub2APIMaxPoolAccounts {
		ordered = ordered[:upstreamSub2APIMaxPoolAccounts]
	}

	ids := make([]int64, 0, len(ordered))
	for _, item := range ordered {
		if item.ID > 0 {
			ids = append(ids, item.ID)
		}
	}

	batchUsage := map[string]upstreamAdminAccountUsageInfo{}
	batchErrors := map[string]string{}
	if len(ids) > 0 {
		reqPayload, _ := json.Marshal(map[string]any{
			"account_ids": ids,
			"force":       forceUsage,
		})
		batchURL := origin + "/api/v1/admin/accounts/usage/batch"
		if batchBody, _, batchErr := s.doAdminAPIRequest(ctx, account, target, http.MethodPost, batchURL, adminKey, reqPayload); batchErr == nil {
			var parsed upstreamAdminBatchUsageEnvelope
			if json.Unmarshal(batchBody, &parsed) == nil {
				if parsed.Data.Usage != nil {
					batchUsage = parsed.Data.Usage
				}
				if parsed.Data.Errors != nil {
					batchErrors = parsed.Data.Errors
				}
			}
		}
	}

	now := s.currentTime().UTC()
	out := make([]UpstreamSub2APIPoolAccountUsage, 0, len(ordered))
	for _, item := range ordered {
		idKey := strconv.FormatInt(item.ID, 10)
		entry := UpstreamSub2APIPoolAccountUsage{
			AccountID:        item.ID,
			Name:             sanitizeProbeText(item.Name, 100),
			Platform:         sanitizeProbeText(item.Platform, 32),
			Type:             sanitizeProbeText(item.Type, 32),
			Status:           sanitizeProbeText(item.Status, 32),
			Schedulable:      item.Schedulable,
			UnavailableUntil: latestFutureUpstreamTimestamp(now, item.RateLimitResetAt, item.OverloadUntil, item.TempUnschedulableUntil),
		}
		if u, ok := batchUsage[idKey]; ok {
			entry.FiveHour = convertAdminUsageProgress(u.FiveHour)
			entry.SevenDay = convertAdminUsageProgress(u.SevenDay)
			entry.SevenDaySonnet = convertAdminUsageProgress(u.SevenDaySonnet)
			entry.SevenDayFable = convertAdminUsageProgress(u.SevenDayFable)
			entry.ThirtyDay = convertAdminUsageProgress(u.ThirtyDay)
			entry.Error = sanitizeProbeText(u.Error, 160)
		}
		if entry.Error == "" {
			if errMsg, ok := batchErrors[idKey]; ok {
				entry.Error = sanitizeProbeText(errMsg, 160)
			}
		}
		// Fallback to passive extra fields returned in the list response when batch usage was unavailable.
		if entry.FiveHour == nil && entry.SevenDay == nil && item.Extra != nil {
			if v, ok := resolveAccountExtraNumber(item.Extra, "codex_5h_used_percent"); ok && v >= 0 {
				var resetsAt *time.Time
				if resetStr, ok := item.Extra["codex_5h_reset_at"].(string); ok {
					resetsAt = parseOptionalRFC3339(&resetStr)
				}
				entry.FiveHour = &UpstreamSub2APIWindowUsage{Utilization: v, ResetsAt: resetsAt}
			}
			if v, ok := resolveAccountExtraNumber(item.Extra, "codex_7d_used_percent"); ok && v >= 0 {
				var resetsAt *time.Time
				if resetStr, ok := item.Extra["codex_7d_reset_at"].(string); ok {
					resetsAt = parseOptionalRFC3339(&resetStr)
				}
				entry.SevenDay = &UpstreamSub2APIWindowUsage{Utilization: v, ResetsAt: resetsAt}
			}
			if entry.FiveHour == nil {
				if v, ok := resolveAccountExtraNumber(item.Extra, "session_window_utilization"); ok && v >= 0 {
					pct := v
					if pct <= 1.0 {
						pct *= 100
					}
					entry.FiveHour = &UpstreamSub2APIWindowUsage{Utilization: pct}
				}
			}
			if entry.SevenDay == nil {
				if v, ok := resolveAccountExtraNumber(item.Extra, "passive_usage_7d_utilization"); ok && v >= 0 {
					pct := v
					if pct <= 1.0 {
						pct *= 100
					}
					var resetsAt *time.Time
					if resetEpoch, ok := resolveAccountExtraNumber(item.Extra, "passive_usage_7d_reset"); ok && resetEpoch > 0 {
						t := time.Unix(int64(resetEpoch), 0).UTC()
						resetsAt = &t
					}
					entry.SevenDay = &UpstreamSub2APIWindowUsage{Utilization: pct, ResetsAt: resetsAt}
				}
			}
			if entry.SevenDayFable == nil {
				if v, ok := resolveAccountExtraNumber(item.Extra, "passive_usage_7d_oi_utilization"); ok && v >= 0 {
					pct := v
					if pct <= 1.0 {
						pct *= 100
					}
					var resetsAt *time.Time
					if resetEpoch, ok := resolveAccountExtraNumber(item.Extra, "passive_usage_7d_oi_reset"); ok && resetEpoch > 0 {
						t := time.Unix(int64(resetEpoch), 0).UTC()
						resetsAt = &t
					}
					entry.SevenDayFable = &UpstreamSub2APIWindowUsage{Utilization: pct, ResetsAt: resetsAt}
				}
			}
		}
		out = append(out, entry)
	}
	return out, groupID, nil
}

func latestFutureUpstreamTimestamp(now time.Time, rawTimestamps ...*string) *time.Time {
	var latest *time.Time
	for _, raw := range rawTimestamps {
		ts := parseOptionalRFC3339(raw)
		if ts == nil || !now.Before(*ts) {
			continue
		}
		if latest == nil || ts.After(*latest) {
			t := *ts
			latest = &t
		}
	}
	return latest
}

type upstreamWindowReading struct {
	utilization float64
	hasUtil     bool
	resetsAt    *time.Time
}

type upstreamPoolWindowCandidate struct {
	status           string
	schedulable      bool
	unavailableUntil *time.Time
	fiveHour         upstreamWindowReading
	sevenDay         upstreamWindowReading
}

type upstreamRateLimitReading struct {
	window  string
	limit   float64
	used    float64
	resetAt *time.Time
}

type upstreamSubscriptionWeeklyReading struct {
	weeklyLimitUSD    float64
	hasWeeklyLimit    bool
	weeklyUsageUSD    float64
	weeklyWindowStart *time.Time
	expiresAt         *time.Time
}

// upstreamBillingProbeResetWindowEnd extracts the soonest active reset timestamp
// for the requested window ("7d" or "5h") from an API-key account's persisted
// upstream_billing_probe usage snapshot so upstream-synced Sub2API accounts can
// participate in same-priority soonest-reset scheduling alongside local OAuth
// and Codex accounts.
func upstreamBillingProbeResetWindowEnd(account *Account, window string, now time.Time) (time.Time, bool) {
	if account == nil || len(account.Extra) == 0 {
		return time.Time{}, false
	}
	if account.Type != "" && account.Type != AccountTypeAPIKey {
		return time.Time{}, false
	}
	rawProbe, ok := account.Extra[UpstreamBillingProbeExtraKey]
	if !ok || rawProbe == nil {
		return time.Time{}, false
	}
	switch typed := rawProbe.(type) {
	case *UpstreamBillingProbeSnapshot:
		if typed == nil || typed.Usage == nil {
			return time.Time{}, false
		}
		return upstreamUsageDataResetWindowEnd(typed.Usage, window, now)
	case UpstreamBillingProbeSnapshot:
		if typed.Usage == nil {
			return time.Time{}, false
		}
		return upstreamUsageDataResetWindowEnd(typed.Usage, window, now)
	case map[string]any:
		rawUsage, ok := typed["usage"]
		if !ok || rawUsage == nil {
			return time.Time{}, false
		}
		return upstreamRawUsageResetWindowEnd(rawUsage, window, now)
	default:
		return time.Time{}, false
	}
}

func upstreamUsageDataResetWindowEnd(usage *UpstreamSub2APIUsageData, window string, now time.Time) (time.Time, bool) {
	if usage == nil {
		return time.Time{}, false
	}
	if usage.ExpiresAt != nil && !now.Before(*usage.ExpiresAt) {
		return time.Time{}, false
	}
	if len(usage.PoolAccounts) > 0 {
		var (
			minEnd          time.Time
			hasMin          bool
			hasEligiblePool bool
		)
		for _, pool := range usage.PoolAccounts {
			candidate := upstreamPoolWindowCandidate{
				status:           pool.Status,
				schedulable:      pool.Schedulable,
				unavailableUntil: pool.UnavailableUntil,
				fiveHour:         upstreamWindowReadingFromStruct(pool.FiveHour),
				sevenDay:         upstreamWindowReadingFromStruct(pool.SevenDay),
			}
			end, hasReset, eligible := evaluateUpstreamPoolAccount(candidate, window, now)
			if eligible {
				hasEligiblePool = true
			}
			if hasReset && (!hasMin || end.Before(minEnd)) {
				minEnd = end
				hasMin = true
			}
		}
		if hasMin {
			return minEnd, true
		}
		if !hasEligiblePool {
			return time.Time{}, false
		}
	}

	rateLimits := make([]upstreamRateLimitReading, 0, len(usage.RateLimits))
	for _, rl := range usage.RateLimits {
		rateLimits = append(rateLimits, upstreamRateLimitReading{
			window:  rl.Window,
			limit:   rl.Limit,
			used:    rl.Used,
			resetAt: rl.ResetAt,
		})
	}
	var sub *upstreamSubscriptionWeeklyReading
	if usage.Subscription != nil {
		reading := upstreamSubscriptionWeeklyReading{
			weeklyUsageUSD:    usage.Subscription.WeeklyUsageUSD,
			weeklyWindowStart: usage.Subscription.WeeklyWindowStart,
			expiresAt:         usage.Subscription.ExpiresAt,
		}
		if usage.Subscription.WeeklyLimitUSD != nil {
			reading.weeklyLimitUSD = *usage.Subscription.WeeklyLimitUSD
			reading.hasWeeklyLimit = true
		}
		sub = &reading
	}
	return evaluateUpstreamKeyLevelResetWindow(rateLimits, sub, window, now)
}

func upstreamRawUsageResetWindowEnd(rawUsage any, window string, now time.Time) (time.Time, bool) {
	switch typed := rawUsage.(type) {
	case *UpstreamSub2APIUsageData:
		return upstreamUsageDataResetWindowEnd(typed, window, now)
	case UpstreamSub2APIUsageData:
		return upstreamUsageDataResetWindowEnd(&typed, window, now)
	case map[string]any:
		if expiresAt := parseSchedulingResetAt(typed["expires_at"]); expiresAt != nil && !now.Before(*expiresAt) {
			return time.Time{}, false
		}
		if rawPools, ok := typed["pool_accounts"]; ok && rawPools != nil {
			var (
				minEnd          time.Time
				hasMin          bool
				hasPoolAccounts bool
				hasEligiblePool bool
			)
			forEachUpstreamPoolCandidate(rawPools, func(candidate upstreamPoolWindowCandidate) {
				hasPoolAccounts = true
				end, hasReset, eligible := evaluateUpstreamPoolAccount(candidate, window, now)
				if eligible {
					hasEligiblePool = true
				}
				if hasReset && (!hasMin || end.Before(minEnd)) {
					minEnd = end
					hasMin = true
				}
			})
			if hasPoolAccounts {
				if hasMin {
					return minEnd, true
				}
				if !hasEligiblePool {
					return time.Time{}, false
				}
			}
		}

		rateLimits := extractUpstreamRateLimits(typed["rate_limits"])
		sub := extractUpstreamSubscriptionWeekly(typed["subscription"])
		return evaluateUpstreamKeyLevelResetWindow(rateLimits, sub, window, now)
	default:
		return time.Time{}, false
	}
}

func forEachUpstreamPoolCandidate(rawPools any, fn func(upstreamPoolWindowCandidate)) {
	switch typed := rawPools.(type) {
	case []UpstreamSub2APIPoolAccountUsage:
		for _, pool := range typed {
			fn(upstreamPoolWindowCandidate{
				status:           pool.Status,
				schedulable:      pool.Schedulable,
				unavailableUntil: pool.UnavailableUntil,
				fiveHour:         upstreamWindowReadingFromStruct(pool.FiveHour),
				sevenDay:         upstreamWindowReadingFromStruct(pool.SevenDay),
			})
		}
	case []*UpstreamSub2APIPoolAccountUsage:
		for _, pool := range typed {
			if pool == nil {
				continue
			}
			fn(upstreamPoolWindowCandidate{
				status:           pool.Status,
				schedulable:      pool.Schedulable,
				unavailableUntil: pool.UnavailableUntil,
				fiveHour:         upstreamWindowReadingFromStruct(pool.FiveHour),
				sevenDay:         upstreamWindowReadingFromStruct(pool.SevenDay),
			})
		}
	case []any:
		for _, item := range typed {
			switch p := item.(type) {
			case UpstreamSub2APIPoolAccountUsage:
				fn(upstreamPoolWindowCandidate{
					status:           p.Status,
					schedulable:      p.Schedulable,
					unavailableUntil: p.UnavailableUntil,
					fiveHour:         upstreamWindowReadingFromStruct(p.FiveHour),
					sevenDay:         upstreamWindowReadingFromStruct(p.SevenDay),
				})
			case *UpstreamSub2APIPoolAccountUsage:
				if p == nil {
					continue
				}
				fn(upstreamPoolWindowCandidate{
					status:           p.Status,
					schedulable:      p.Schedulable,
					unavailableUntil: p.UnavailableUntil,
					fiveHour:         upstreamWindowReadingFromStruct(p.FiveHour),
					sevenDay:         upstreamWindowReadingFromStruct(p.SevenDay),
				})
			case map[string]any:
				status, _ := p["status"].(string)
				schedulable := true
				if rawSched, exists := p["schedulable"]; exists {
					if b, ok := rawSched.(bool); ok {
						schedulable = b
					}
				}
				fn(upstreamPoolWindowCandidate{
					status:           status,
					schedulable:      schedulable,
					unavailableUntil: parseSchedulingResetAt(p["unavailable_until"]),
					fiveHour:         extractUpstreamWindowReading(p["five_hour"]),
					sevenDay:         extractUpstreamWindowReading(p["seven_day"]),
				})
			}
		}
	}
}

func upstreamWindowReadingFromStruct(w *UpstreamSub2APIWindowUsage) upstreamWindowReading {
	if w == nil {
		return upstreamWindowReading{}
	}
	return upstreamWindowReading{
		utilization: w.Utilization,
		hasUtil:     true,
		resetsAt:    w.ResetsAt,
	}
}

func extractUpstreamWindowReading(raw any) upstreamWindowReading {
	switch typed := raw.(type) {
	case *UpstreamSub2APIWindowUsage:
		return upstreamWindowReadingFromStruct(typed)
	case UpstreamSub2APIWindowUsage:
		return upstreamWindowReadingFromStruct(&typed)
	case map[string]any:
		util, hasUtil := resolveAccountExtraNumber(typed, "utilization")
		return upstreamWindowReading{
			utilization: util,
			hasUtil:     hasUtil,
			resetsAt:    parseSchedulingResetAt(typed["resets_at"]),
		}
	default:
		return upstreamWindowReading{}
	}
}

func upstreamWindowReadingExhausted(reading upstreamWindowReading, now time.Time) bool {
	return reading.hasUtil &&
		!math.IsNaN(reading.utilization) &&
		!math.IsInf(reading.utilization, 0) &&
		reading.utilization >= 100 &&
		reading.resetsAt != nil &&
		now.Before(*reading.resetsAt)
}

func evaluateUpstreamPoolAccount(pool upstreamPoolWindowCandidate, window string, now time.Time) (time.Time, bool, bool) {
	if status := strings.TrimSpace(pool.status); status != "" && !strings.EqualFold(status, StatusActive) {
		return time.Time{}, false, false
	}
	if !pool.schedulable {
		return time.Time{}, false, false
	}
	if pool.unavailableUntil != nil && now.Before(*pool.unavailableUntil) {
		return time.Time{}, false, false
	}
	if upstreamWindowReadingExhausted(pool.fiveHour, now) || upstreamWindowReadingExhausted(pool.sevenDay, now) {
		return time.Time{}, false, false
	}
	var target *time.Time
	switch window {
	case "7d":
		target = pool.sevenDay.resetsAt
	case "5h":
		target = pool.fiveHour.resetsAt
	}
	if target != nil && now.Before(*target) {
		return *target, true, true
	}
	return time.Time{}, false, true
}

func extractUpstreamRateLimits(raw any) []upstreamRateLimitReading {
	switch typed := raw.(type) {
	case []UpstreamSub2APIRateLimitWindow:
		out := make([]upstreamRateLimitReading, 0, len(typed))
		for _, rl := range typed {
			out = append(out, upstreamRateLimitReading{
				window:  rl.Window,
				limit:   rl.Limit,
				used:    rl.Used,
				resetAt: rl.ResetAt,
			})
		}
		return out
	case []any:
		out := make([]upstreamRateLimitReading, 0, len(typed))
		for _, item := range typed {
			switch rl := item.(type) {
			case UpstreamSub2APIRateLimitWindow:
				out = append(out, upstreamRateLimitReading{
					window:  rl.Window,
					limit:   rl.Limit,
					used:    rl.Used,
					resetAt: rl.ResetAt,
				})
			case map[string]any:
				win, _ := rl["window"].(string)
				limit, _ := resolveAccountExtraNumber(rl, "limit")
				used, _ := resolveAccountExtraNumber(rl, "used")
				out = append(out, upstreamRateLimitReading{
					window:  win,
					limit:   limit,
					used:    used,
					resetAt: parseSchedulingResetAt(rl["reset_at"]),
				})
			}
		}
		return out
	default:
		return nil
	}
}

func extractUpstreamSubscriptionWeekly(raw any) *upstreamSubscriptionWeeklyReading {
	switch typed := raw.(type) {
	case *UpstreamSub2APISubscription:
		if typed == nil {
			return nil
		}
		out := &upstreamSubscriptionWeeklyReading{
			weeklyUsageUSD:    typed.WeeklyUsageUSD,
			weeklyWindowStart: typed.WeeklyWindowStart,
			expiresAt:         typed.ExpiresAt,
		}
		if typed.WeeklyLimitUSD != nil {
			out.weeklyLimitUSD = *typed.WeeklyLimitUSD
			out.hasWeeklyLimit = true
		}
		return out
	case UpstreamSub2APISubscription:
		return extractUpstreamSubscriptionWeekly(&typed)
	case map[string]any:
		limit, hasLimit := resolveAccountExtraNumber(typed, "weekly_limit_usd")
		used, _ := resolveAccountExtraNumber(typed, "weekly_usage_usd")
		return &upstreamSubscriptionWeeklyReading{
			weeklyLimitUSD:    limit,
			hasWeeklyLimit:    hasLimit,
			weeklyUsageUSD:    used,
			weeklyWindowStart: parseSchedulingResetAt(typed["weekly_window_start"]),
			expiresAt:         parseSchedulingResetAt(typed["expires_at"]),
		}
	default:
		return nil
	}
}

func evaluateUpstreamKeyLevelResetWindow(
	rateLimits []upstreamRateLimitReading,
	sub *upstreamSubscriptionWeeklyReading,
	window string,
	now time.Time,
) (time.Time, bool) {
	var (
		minEnd time.Time
		hasMin bool
	)
	for _, rl := range rateLimits {
		if math.IsNaN(rl.limit) || math.IsInf(rl.limit, 0) || rl.limit <= 0 {
			continue
		}
		if !math.IsNaN(rl.used) && !math.IsInf(rl.used, 0) && rl.used >= rl.limit &&
			rl.resetAt != nil && now.Before(*rl.resetAt) {
			return time.Time{}, false
		}
		if strings.EqualFold(strings.TrimSpace(rl.window), window) && rl.resetAt != nil && now.Before(*rl.resetAt) {
			if !hasMin || rl.resetAt.Before(minEnd) {
				minEnd = *rl.resetAt
				hasMin = true
			}
		}
	}

	if sub != nil {
		if sub.expiresAt != nil && !now.Before(*sub.expiresAt) {
			return minEnd, hasMin
		}
		if sub.hasWeeklyLimit && !math.IsNaN(sub.weeklyLimitUSD) && !math.IsInf(sub.weeklyLimitUSD, 0) && sub.weeklyLimitUSD > 0 && sub.weeklyWindowStart != nil {
			weeklyEnd := sub.weeklyWindowStart.Add(7 * 24 * time.Hour)
			if now.Before(weeklyEnd) {
				if !math.IsNaN(sub.weeklyUsageUSD) && !math.IsInf(sub.weeklyUsageUSD, 0) && sub.weeklyUsageUSD >= sub.weeklyLimitUSD {
					return time.Time{}, false
				}
				if window == "7d" && (!hasMin || weeklyEnd.Before(minEnd)) {
					minEnd = weeklyEnd
					hasMin = true
				}
			}
		}
	}

	return minEnd, hasMin
}
