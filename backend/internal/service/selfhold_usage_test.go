package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func selfHoldTestAccount() *Account {
	return &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"account_mode": "selfhold", "base_url": "https://models.example.com", "api_key": "model-key",
		selfHoldPanelURL: "http://panel.example.com/usage/", selfHoldPanelUser: "viewer", selfHoldPanelPassword: "panel-password",
	}}
}

func TestSelfHoldPanelQuotaAndGatewayCredentials(t *testing.T) {
	a := selfHoldTestAccount()
	recorder := httptest.NewRecorder()
	_, _ = recorder.Body.WriteString(`{"active":"b","accounts":[{"id":"a","usage":{"error":"inactive"}},{"id":"b","usage":{"five_hour":{"utilization":10,"utilization_precise":9.2,"resets_at":"2026-12-06T12:59:59.807994+00:00"},"seven_day":{"utilization":13,"utilization_precise":12.3},"limits":[{"kind":"weekly_scoped","group":"weekly","percent":90,"scope":{"model":{"display_name":"Sonnet"}}},{"kind":"weekly_scoped","group":"weekly","is_active":false,"percent":2,"percent_precise":1.1,"scope":{"model":{"display_name":"Fable"},"surface":null}}]}}]}`)
	client := &http.Client{Transport: selfHoldTestTransport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "http://panel.example.com/usage/api/usage/all", req.URL.String())
		user, pass, ok := req.BasicAuth()
		require.True(t, ok)
		require.Equal(t, "viewer", user)
		require.Equal(t, "panel-password", pass)
		require.Empty(t, req.Header.Get("x-api-key"))
		return recorder.Result(), nil
	})}
	info, err := fetchSelfHoldUsage(context.Background(), a, client)
	require.NoError(t, err)
	require.Equal(t, 9.2, info.FiveHour.Utilization)
	require.NotNil(t, info.FiveHour.ResetsAt)
	require.Equal(t, 12.3, info.SevenDay.Utilization)
	require.Equal(t, 1.1, info.SevenDayFable.Utilization)

	models, err := (&AccountTestService{cfg: &config.Config{}}).buildUpstreamModelsRequest(context.Background(), a)
	require.NoError(t, err)
	require.Equal(t, "https://models.example.com/v1/models", models.URL.String())
	require.Equal(t, "model-key", models.Header.Get("x-api-key"))
	require.Empty(t, models.Header.Get("Authorization"))

	svc := &GatewayService{cfg: &config.Config{}}
	body := []byte(`{"model":"claude-haiku-4-5","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req, _, err := svc.buildUpstreamRequest(context.Background(), c, a, body, a.GetCredential("api_key"), "apikey", "claude-haiku-4-5", false, false)
	require.NoError(t, err)
	require.Equal(t, "models.example.com", req.URL.Host)
	require.Equal(t, "model-key", req.Header.Get("x-api-key"))
	require.Empty(t, req.Header.Get("Authorization"))
}

type selfHoldTestTransport func(*http.Request) (*http.Response, error)

func (f selfHoldTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestSelfHoldMissingAndZeroQuota(t *testing.T) {
	info, err := parseSelfHoldUsage([]byte(`{"accounts":[{"active":true,"usage":{"seven_day":{"utilization":10,"utilization_precise":0}}}]}`))
	require.NoError(t, err)
	require.Zero(t, info.SevenDay.Utilization)
	require.Nil(t, info.FiveHour)
	require.Nil(t, info.SevenDayFable)
	for _, body := range []string{`{}`, `{"accounts":[{"active":true,"usage":null}]}`, `{"accounts":[{"active":true,"usage":{"error":"bad credentials"}}]}`} {
		_, err := parseSelfHoldUsage([]byte(body))
		require.Error(t, err)
	}
}

func TestSelfHoldPanelValidation(t *testing.T) {
	for _, raw := range []string{"ftp://panel.test/usage", "https://viewer:secret@panel.test/usage", "http://localhost/usage", "http://10.0.0.1/usage", "https://panel.test/usage?token=secret"} {
		_, err := selfHoldUsageEndpoint(raw)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "secret")
	}
	a := selfHoldTestAccount()
	delete(a.Credentials, selfHoldPanelPassword)
	require.Error(t, validateSelfHoldAccount(a))
}

// Opt-in smoke test for the configured operator panel. Never persist its credentials.
func TestSelfHoldLivePanel(t *testing.T) {
	panelURL := os.Getenv("SELFHOLD_TEST_PANEL_URL")
	if panelURL == "" {
		t.Skip("requires a live SelfHold panel")
	}
	a := selfHoldTestAccount()
	a.Credentials[selfHoldPanelURL] = panelURL
	a.Credentials[selfHoldPanelUser] = os.Getenv("SELFHOLD_TEST_PANEL_USER")
	a.Credentials[selfHoldPanelPassword] = os.Getenv("SELFHOLD_TEST_PANEL_PASSWORD")
	info, err := (&AccountUsageService{}).GetUsageForAccount(context.Background(), a)
	require.NoError(t, err)
	for _, w := range []struct {
		name string
		p    *UsageProgress
	}{{"5h", info.FiveHour}, {"7d", info.SevenDay}, {"7d Fable", info.SevenDayFable}} {
		require.NotNil(t, w.p)
		require.NotNil(t, w.p.ResetsAt)
		t.Logf("%s used %.2f%% resets %s", w.name, w.p.Utilization, w.p.ResetsAt.UTC())
	}
}
