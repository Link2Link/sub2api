package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type upstreamSiteTestEncryptor struct{}

func (upstreamSiteTestEncryptor) Encrypt(plaintext string) (string, error) {
	return "enc:" + plaintext, nil
}

func (upstreamSiteTestEncryptor) Decrypt(ciphertext string) (string, error) {
	return strings.TrimPrefix(ciphertext, "enc:"), nil
}

func TestUpstreamSub2APISiteConfigCRUD(t *testing.T) {
	settingRepo := &upstreamBillingProbeSettingRepo{}
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &httpUpstreamRecorder{}, settingRepo)
	svc.SetEncryptor(upstreamSiteTestEncryptor{})

	created, err := svc.UpsertUpstreamSite(context.Background(), UpstreamSub2APISiteUpsertInput{
		BaseURL:     "https://VPS2.Example.com:443/v1/messages",
		Name:        "VPS2 主站",
		AdminAPIKey: "adm_sc_secret_1234567890",
	})
	require.NoError(t, err)
	require.Equal(t, "https://vps2.example.com", created.Origin)
	require.Equal(t, "VPS2 主站", created.Name)
	require.True(t, created.HasAdminAPIKey)
	require.Equal(t, "adm_sc…7890", created.AdminAPIKeyMasked)
	// Never persist plaintext admin key.
	require.NotContains(t, settingRepo.values[SettingKeyUpstreamSub2APISites], `"adm_sc_secret_1234567890"`)
	require.Contains(t, settingRepo.values[SettingKeyUpstreamSub2APISites], `"enc:adm_sc_secret_1234567890"`)

	// Updating name only preserves existing encrypted admin key.
	updated, err := svc.UpsertUpstreamSite(context.Background(), UpstreamSub2APISiteUpsertInput{
		BaseURL: "https://vps2.example.com/v1",
		Name:    "VPS2 重命名",
	})
	require.NoError(t, err)
	require.Equal(t, "VPS2 重命名", updated.Name)
	require.True(t, updated.HasAdminAPIKey)
	require.Equal(t, "adm_sc…7890", updated.AdminAPIKeyMasked)

	origin, plain, ok := svc.lookupSiteAdminAPIKey(context.Background(), "https://vps2.example.com/v1")
	require.True(t, ok)
	require.Equal(t, "https://vps2.example.com", origin)
	require.Equal(t, "adm_sc_secret_1234567890", plain)

	listed, err := svc.ListUpstreamSites(context.Background())
	require.NoError(t, err)
	require.Len(t, listed, 1)

	require.NoError(t, svc.DeleteUpstreamSite(context.Background(), "https://vps2.example.com/v1"))
	listed, err = svc.ListUpstreamSites(context.Background())
	require.NoError(t, err)
	require.Empty(t, listed)
}

func TestUpstreamBillingProbeAccountUsageFetchesPoolSubscriptionWindows(t *testing.T) {
	fixedNow := time.Date(2026, time.July, 13, 14, 0, 0, 0, time.UTC)
	account := &Account{
		ID:          91,
		Name:        "wangxc120@gmail.com",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 2,
		Credentials: map[string]any{
			"api_key":  "sk-vps2-user-key",
			"base_url": "https://vps2.example/v1",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey: map[string]any{
				"status": UpstreamBillingProbeStatusOK,
				"data": map[string]any{
					"object":                    "sub2api.key_billing",
					"schema_version":            1,
					"billing_scope":             "token",
					"group_id":                  12,
					"group_rate_multiplier":     1.0,
					"resolved_rate_multiplier":  1.0,
					"peak_rate_enabled":         false,
					"effective_rate_multiplier": 1.0,
					"observed_at":               "2026-07-13T13:00:00Z",
				},
				"last_attempt_at": "2026-07-13T13:00:00Z",
				"next_probe_at":   "2026-07-13T13:30:00Z",
			},
		},
	}

	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	settingRepo := &upstreamBillingProbeSettingRepo{}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		// 1) GET /v1/usage?days=1
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"mode": "unrestricted",
				"planName": "钱包余额",
				"remaining": 999999999,
				"balance": 999999999,
				"unit": "USD"
			}`)),
		},
		// 2) GET /api/v1/admin/accounts?group=12&lite=true&page=1&page_size=100
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"code": 0,
				"data": {
					"items": [
						{"id": 501, "name": "wangxc120@gmail.com", "platform": "anthropic", "type": "oauth", "status": "active", "schedulable": true},
						{"id": 502, "name": "other-apikey", "platform": "anthropic", "type": "apikey", "status": "active", "schedulable": true}
					],
					"total": 2
				}
			}`)),
		},
		// 3) POST /api/v1/admin/accounts/usage/batch
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"code": 0,
				"data": {
					"usage": {
						"501": {
							"five_hour": {"utilization": 32.5, "resets_at": "2026-07-13T18:00:00Z"},
							"seven_day": {"utilization": 64.0, "resets_at": "2026-07-18T00:00:00Z"},
							"seven_day_sonnet": {"utilization": 18.0, "resets_at": "2026-07-18T00:00:00Z"}
						}
					},
					"errors": {}
				}
			}`)),
		},
	}}

	svc := newUpstreamBillingProbeTestService(repo, upstream, settingRepo)
	svc.SetEncryptor(upstreamSiteTestEncryptor{})
	svc.now = func() time.Time { return fixedNow }

	_, err := svc.UpsertUpstreamSite(context.Background(), UpstreamSub2APISiteUpsertInput{
		BaseURL:     "https://vps2.example",
		AdminAPIKey: "adm_sc_readonly_key",
	})
	require.NoError(t, err)

	snapshot, err := svc.ProbeAccountUsage(context.Background(), account.ID)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	require.NotNil(t, snapshot.Usage)
	require.Len(t, upstream.requests, 3)

	// Verify admin API calls used x-api-key header and queried group=12.
	require.Equal(t, "https://vps2.example/api/v1/admin/accounts?group=12&lite=true&page=1&page_size=100", upstream.requests[1].URL.String())
	require.Equal(t, "adm_sc_readonly_key", upstream.requests[1].Header.Get("x-api-key"))
	require.Equal(t, "https://vps2.example/api/v1/admin/accounts/usage/batch", upstream.requests[2].URL.String())
	require.Equal(t, "adm_sc_readonly_key", upstream.requests[2].Header.Get("x-api-key"))
	var batchReq struct {
		AccountIDs []int64 `json:"account_ids"`
		Force      bool    `json:"force"`
	}
	require.NoError(t, json.Unmarshal(upstream.lastBody, &batchReq))
	require.Equal(t, []int64{501}, batchReq.AccountIDs)
	require.True(t, batchReq.Force)

	require.NotNil(t, snapshot.Usage.PoolGroupID)
	require.Equal(t, int64(12), *snapshot.Usage.PoolGroupID)
	require.Len(t, snapshot.Usage.PoolAccounts, 1)
	pool := snapshot.Usage.PoolAccounts[0]
	require.Equal(t, int64(501), pool.AccountID)
	require.Equal(t, "wangxc120@gmail.com", pool.Name)
	require.NotNil(t, pool.FiveHour)
	require.Equal(t, 32.5, pool.FiveHour.Utilization)
	require.NotNil(t, pool.SevenDay)
	require.Equal(t, 64.0, pool.SevenDay.Utilization)
	require.NotNil(t, pool.SevenDaySonnet)
	require.Equal(t, 18.0, pool.SevenDaySonnet.Utilization)
	require.Nil(t, pool.UnavailableUntil)
}

func TestUpstreamBillingProbeAccountUsageCapturesPoolUnavailableUntil(t *testing.T) {
	fixedNow := time.Date(2026, time.July, 13, 14, 0, 0, 0, time.UTC)
	account := &Account{
		ID:          92,
		Name:        "pool-paused",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 2,
		Credentials: map[string]any{
			"api_key":  "sk-vps2-user-key",
			"base_url": "https://vps2.example/v1",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey: map[string]any{
				"status": UpstreamBillingProbeStatusOK,
				"data": map[string]any{
					"object":                    "sub2api.key_billing",
					"schema_version":            1,
					"billing_scope":             "token",
					"group_id":                  12,
					"group_rate_multiplier":     1.0,
					"resolved_rate_multiplier":  1.0,
					"peak_rate_enabled":         false,
					"effective_rate_multiplier": 1.0,
					"observed_at":               "2026-07-13T13:00:00Z",
				},
				"last_attempt_at": "2026-07-13T13:00:00Z",
				"next_probe_at":   "2026-07-13T13:30:00Z",
			},
		},
	}

	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	settingRepo := &upstreamBillingProbeSettingRepo{}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"mode":"unrestricted","balance":100,"unit":"USD"}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"code": 0,
				"data": {
					"items": [
						{
							"id": 601,
							"name": "paused-pool",
							"platform": "anthropic",
							"type": "oauth",
							"status": "active",
							"schedulable": true,
							"rate_limit_reset_at": "2026-07-13T13:00:00Z",
							"overload_until": "2026-07-13T15:00:00Z",
							"temp_unschedulable_until": "2026-07-13T20:00:00Z"
						}
					],
					"total": 1
				}
			}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"code": 0,
				"data": {
					"usage": {
						"601": {
							"seven_day": {"utilization": 98.0, "resets_at": "2026-07-13T20:00:00Z"}
						}
					},
					"errors": {}
				}
			}`)),
		},
	}}

	svc := newUpstreamBillingProbeTestService(repo, upstream, settingRepo)
	svc.SetEncryptor(upstreamSiteTestEncryptor{})
	svc.now = func() time.Time { return fixedNow }

	_, err := svc.UpsertUpstreamSite(context.Background(), UpstreamSub2APISiteUpsertInput{
		BaseURL:     "https://vps2.example",
		AdminAPIKey: "adm_sc_readonly_key",
	})
	require.NoError(t, err)

	snapshot, err := svc.ProbeAccountUsage(context.Background(), account.ID)
	require.NoError(t, err)
	require.Len(t, snapshot.Usage.PoolAccounts, 1)
	require.NotNil(t, snapshot.Usage.PoolAccounts[0].UnavailableUntil)
	require.Equal(t, time.Date(2026, time.July, 13, 20, 0, 0, 0, time.UTC), *snapshot.Usage.PoolAccounts[0].UnavailableUntil)
}
