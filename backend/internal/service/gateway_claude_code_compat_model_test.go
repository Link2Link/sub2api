//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func forwardClaudeCodeCompatFixture(t *testing.T, endpoint, model string, account *Account) (*ForwardResult, *httpUpstreamRecorder) {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"stream":true}`, model))
	if endpoint == "/v1/responses" {
		body = []byte(fmt.Sprintf(`{"model":%q,"input":"hi","stream":true}`, model))
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, endpoint, nil)
	upstream := &httpUpstreamRecorder{resp: nativeAnthropicStreamResponse()}
	if endpoint == "/v1/messages/count_tokens" {
		upstream.resp = &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"input_tokens":1}`))}
	}
	svc := &GatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: upstream, rateLimitService: &RateLimitService{}}
	ctx := context.Background()
	var result *ForwardResult
	var err error
	switch endpoint {
	case "/v1/chat/completions":
		result, err = svc.ForwardAsChatCompletions(ctx, c, account, body, nil)
	case "/v1/responses":
		result, err = svc.ForwardAsResponses(ctx, c, account, body, nil)
	default:
		parsed, parseErr := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
		require.NoError(t, parseErr)
		if endpoint == "/v1/messages/count_tokens" {
			err = svc.ForwardCountTokens(ctx, c, account, parsed)
		} else {
			result, err = svc.Forward(ctx, c, account, parsed)
		}
	}
	require.NoError(t, err)
	return result, upstream
}

func TestClaudeCodeCompatPrecedence(t *testing.T) {
	for _, endpoint := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"} {
		t.Run(endpoint, func(t *testing.T) {
			account := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Extra: map[string]any{claudeCodeCompatExtraKey: true, "anthropic_passthrough": true},
				Credentials: map[string]any{"api_key": "fixture-key", "intercept_warmup_requests": true, "header_override_enabled": true,
					"header_overrides": map[string]any{"User-Agent": "custom-agent", "ANTHROPIC-BETA": "custom-beta", "x-stainless-lang": "custom-lang", "x-relay-route": "custom-route"}},
			}
			require.False(t, account.IsInterceptWarmupEnabled())
			_, up := forwardClaudeCodeCompatFixture(t, endpoint, "claude-sonnet-4-6", account)
			h := up.lastReq.Header
			require.Equal(t, claude.DefaultUserAgent(), getHeaderRaw(h, "user-agent"))
			require.Contains(t, getHeaderRaw(h, "anthropic-beta"), claude.BetaClaudeCode)
			require.Equal(t, "js", getHeaderRaw(h, "x-stainless-lang"))
			require.Equal(t, "custom-route", getHeaderRaw(h, "x-relay-route"))
			require.Equal(t, "fixture-key", getHeaderRaw(h, "x-api-key"))
			if endpoint == "/v1/messages/count_tokens" {
				require.Contains(t, getHeaderRaw(h, "anthropic-beta"), claude.BetaTokenCounting)
			} else {
				require.Contains(t, gjson.GetBytes(up.lastBody, "system.0.text").String(), "cc_version="+ExtractCLIVersion(getHeaderRaw(h, "user-agent"))+".")
			}
			if endpoint == "/v1/chat/completions" {
				require.False(t, gjson.GetBytes(up.lastBody, "cache_control").Exists())
			}
			account.Extra[claudeCodeCompatExtraKey] = false
			require.True(t, account.IsInterceptWarmupEnabled())
			require.True(t, account.IsAnthropicAPIKeyPassthroughEnabled())
			_, up = forwardClaudeCodeCompatFixture(t, endpoint, "claude-sonnet-4-6", account)
			require.Equal(t, "custom-agent", getHeaderRaw(up.lastReq.Header, "user-agent"))
			require.Equal(t, "custom-beta", getHeaderRaw(up.lastReq.Header, "anthropic-beta"))
			require.False(t, systemHasBillingAttributionBlock(up.lastBody))
		})
	}
}

func TestClaudeCodeCompatAPIKeyUpstreamModel(t *testing.T) {
	const short = "claude-sonnet-4-5"
	for _, tc := range []struct {
		name    string
		compat  bool
		mapping map[string]any
		want    string
	}{
		{"exact", true, map[string]any{short: "claude-sonnet-4-6", "claude-sonnet-4-6": "wrong-second-hop"}, "claude-sonnet-4-6"},
		{"wildcard_to_short_id", true, map[string]any{"claude-sonnet-*": "claude-haiku-4-5"}, "claude-haiku-4-5"},
		{"identity_mapping", true, map[string]any{short: short}, short},
		{"mapped_model_sampling", true, map[string]any{short: "claude-opus-5-5"}, "claude-opus-5-5"},
		{"unmapped_compat", true, nil, "claude-sonnet-4-5-20250929"},
		{"unmapped_plain_api_key", false, nil, short},
	} {
		for _, endpoint := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"} {
			t.Run(tc.name+endpoint, func(t *testing.T) {
				account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "fixture-key", "model_mapping": tc.mapping},
					Extra:       map[string]any{claudeCodeCompatExtraKey: tc.compat},
				}
				result, upstream := forwardClaudeCodeCompatFixture(t, endpoint, short, account)
				require.Equal(t, tc.want, gjson.GetBytes(upstream.lastBody, "model").String())
				if endpoint != "/v1/messages/count_tokens" {
					require.NotNil(t, result)
					require.Equal(t, short, result.Model)
					require.Equal(t, tc.want, result.UpstreamModel)
				}
				if tc.want == "claude-opus-5-5" {
					require.False(t, gjson.GetBytes(upstream.lastBody, "temperature").Exists())
				}
			})
		}
	}
}
