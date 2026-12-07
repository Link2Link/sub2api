package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestAntigravityNeonWireModel(t *testing.T) {
	const model = "gemini-4-neon"
	for _, protocol := range []string{"chat", "responses", "messages", "gemini"} {
		for _, level := range []string{"", "low", "medium", "high", "xhigh"} {
			t.Run(protocol+"/effort="+level, func(t *testing.T) {
				up := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
				s := newAntigravityCompatService(config.GatewayConfig{}, up)
				a := newAntigravityCompatAccount(AccountTypeOAuth)
				a.Credentials["model_mapping"] = map[string]any{model: model}
				c, _ := newAntigravityCompatContext(http.MethodPost, "/", nil)
				ctx := c.Request.Context()
				var effort string
				var result *ForwardResult
				var err error
				switch protocol {
				case "chat", "messages":
					if level != "" && protocol == "chat" {
						effort = fmt.Sprintf(`,"reasoning_effort":%q`, level)
					} else if level != "" {
						effort = fmt.Sprintf(`,"output_config":{"effort":%q}`, level)
					}
					body := []byte(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]%s}`, model, effort))
					if protocol == "chat" {
						result, err = s.ForwardAsChatCompletions(ctx, c, a, body, nil)
					} else {
						result, err = s.Forward(ctx, c, a, body, false)
					}
				case "responses":
					if level != "" {
						effort = fmt.Sprintf(`,"reasoning":{"effort":%q}`, level)
					}
					result, err = s.ForwardAsResponses(ctx, c, a, []byte(fmt.Sprintf(`{"model":%q,"input":"hello"%s}`, model, effort)), nil)
				case "gemini":
					if level != "" {
						effort = fmt.Sprintf(`,"generationConfig":{"thinkingConfig":{"thinkingLevel":%q}}`, level)
					}
					result, err = s.ForwardGemini(ctx, c, a, model, "generateContent", false, []byte(fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]%s}`, effort)), false)
				}
				require.NoError(t, err)
				want := model + "-" + level
				if level == "" {
					want = model + "-high"
				}
				require.Len(t, up.requestBodies, 1)
				require.Equal(t, want, gjson.GetBytes(up.requestBodies[0], "model").String())
				require.Equal(t, want, result.UpstreamModel)
				require.Equal(t, want, c.GetString(OpsUpstreamModelKey))
			})
		}
	}
}

// Replay a multi-frame thought whose last delta shares a frame with the first
// answer part. A Responses client must be able to reconstruct both by item ID.
func TestAntigravityNeonThoughtToAnswerStream(t *testing.T) {
	for _, protocol := range []string{"chat", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			up := &queuedHTTPUpstreamStub{responses: []*http.Response{agFixture(
				`{"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"Plan. "}]}}]}}`,
				`{"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"Ready.","thoughtSignature":"sig"},{"text":"答案"}]},"finishReason":"STOP"}]}}`,
			)}}
			_, wire, _, _, err := forwardAntigravityFixture(t, protocol, true, up)
			require.NoError(t, err)
			var thinking, answer, reasoningID string
			var types []string
			for _, data := range collectSSEDataPayloads(t, wire) {
				e := gjson.Parse(data)
				if protocol == "chat" {
					thinking += e.Get("choices.0.delta.reasoning_content").String()
					answer += e.Get("choices.0.delta.content").String()
					continue
				}
				typ := e.Get("type").String()
				types = append(types, typ)
				if strings.HasPrefix(typ, "response.reasoning_summary_") {
					require.NotEmpty(t, reasoningID)
					require.Equal(t, reasoningID, e.Get("item_id").String())
					require.Equal(t, "0", e.Get("output_index").String())
					require.Equal(t, "0", e.Get("summary_index").String())
				}
				switch typ {
				case "response.output_item.added":
					if e.Get("item.type").String() == "reasoning" {
						reasoningID = e.Get("item.id").String()
					}
				case "response.reasoning_summary_text.delta":
					thinking += e.Get("delta").String()
				case "response.reasoning_summary_text.done":
					require.Equal(t, thinking, e.Get("text").String())
				case "response.reasoning_summary_part.done":
					require.Equal(t, thinking, e.Get("part.text").String())
				case "response.output_text.delta":
					require.NotEqual(t, reasoningID, e.Get("item_id").String())
					answer += e.Get("delta").String()
				case "response.completed":
					require.Equal(t, thinking, e.Get("response.output.0.summary.0.text").String())
					require.Equal(t, answer, e.Get("response.output.1.content.0.text").String())
				}
			}
			require.Equal(t, "Plan. Ready.", thinking)
			require.Equal(t, "答案", answer)
			if protocol == "responses" {
				require.Equal(t, []string{"response.created", "response.output_item.added", "response.reasoning_summary_part.added",
					"response.reasoning_summary_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
					"response.reasoning_summary_part.done", "response.output_item.done", "response.output_item.added", "response.content_part.added",
					"response.output_text.delta", "response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed"}, types)
			}
		})
	}
}

func TestAntigravityNeonWireAliasAndSearch(t *testing.T) {
	up := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
	s := newAntigravityCompatService(config.GatewayConfig{}, up)
	a := newAntigravityCompatAccount(AccountTypeOAuth)
	a.Credentials["model_mapping"] = map[string]any{"custom-neon": "gemini-4-neon"}
	body := []byte(`{"model":"custom-neon","output_config":{"effort":"xhigh"},"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`)
	c, _ := newAntigravityCompatContext(http.MethodPost, "/v1/messages", body)
	_, err := s.Forward(c.Request.Context(), c, a, body, false)
	require.NoError(t, err)
	require.Len(t, up.requestBodies, 1)
	require.Equal(t, "gemini-4-neon-xhigh", gjson.GetBytes(up.requestBodies[0], "model").String())
	require.True(t, gjson.GetBytes(up.requestBodies[0], "request.tools.0.googleSearch").Exists())
	require.Equal(t, "agent", gjson.GetBytes(up.requestBodies[0], "requestType").String())
}

func TestAntigravityNeonWireAccountTest(t *testing.T) {
	up := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse(), antigravityCompatSuccessResponse()}}
	s := newAntigravityCompatService(config.GatewayConfig{}, up)
	a := newAntigravityCompatAccount(AccountTypeOAuth)
	a.Credentials["model_mapping"] = map[string]any{"gemini-4-neon": "gemini-4-neon", "gemini-4-neon-low": "gemini-4-neon"}
	for i, requested := range []string{"gemini-4-neon", "gemini-4-neon-low"} {
		want := []string{"gemini-4-neon-high", "gemini-4-neon-low"}[i]
		result, err := s.TestConnection(context.Background(), a, requested)
		require.NoError(t, err)
		require.Equal(t, want, result.MappedModel)
		require.Equal(t, want, gjson.GetBytes(up.requestBodies[i], "model").String())
	}
}

func TestAntigravityNeonWireChat404(t *testing.T) {
	const rawErrBody = `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`
	respHeaders := http.Header{
		"Content-Type":         []string{"application/json"},
		"X-Request-Id":         []string{"up-req-404"},
		"X-Guploader-Uploadid": []string{"upload-404"},
	}
	up := &queuedHTTPUpstreamStub{responses: []*http.Response{{
		StatusCode: http.StatusNotFound,
		Header:     respHeaders,
		Body:       io.NopCloser(strings.NewReader(rawErrBody)),
	}}}
	s := newAntigravityCompatService(config.GatewayConfig{
		LogUpstreamErrorBody:         true,
		LogUpstreamErrorBodyMaxBytes: 2048,
	}, up)
	a := newAntigravityCompatAccount(AccountTypeOAuth)
	a.Credentials["model_mapping"] = map[string]any{"gemini-4-neon": "gemini-4-neon"}

	core, observed := observer.New(zap.WarnLevel)
	body := []byte(`{"model":"gemini-4-neon","stream":true,"reasoning_effort":"xhigh","messages":[{"role":"user","content":"secret-user-prompt-do-not-log"}]}`)
	c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/chat/completions", body)
	ctx := logger.IntoContext(c.Request.Context(), zap.New(core))
	c.Request = c.Request.WithContext(ctx)

	_, err := s.ForwardAsChatCompletions(ctx, c, a, body, nil)
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Len(t, up.requestBodies, 1)
	require.Equal(t, "gemini-4-neon-xhigh", gjson.GetBytes(up.requestBodies[0], "model").String())
	require.Equal(t, "gemini-4-neon-xhigh", c.GetString(OpsUpstreamModelKey))

	// Ops 上游错误事件必须保留完整 Detail 与 UpstreamURL，避免落库时覆盖清空 upstream_error_detail。
	rawEvents, exists := c.Get(OpsUpstreamErrorsKey)
	require.True(t, exists)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "http_error", events[0].Kind)
	require.Equal(t, http.StatusNotFound, events[0].UpstreamStatusCode)
	require.Equal(t, "up-req-404", events[0].UpstreamRequestID)
	require.Equal(t, rawErrBody, events[0].Detail)
	require.Contains(t, events[0].UpstreamURL, "/v1internal:streamGenerateContent")
	require.NotContains(t, events[0].UpstreamURL, "?")

	// 结构化 4xx 诊断日志需记录模型、路由、计数和上游响应体，但不能泄露提示词正文。
	entries := observed.FilterMessage("antigravity.upstream_http_error").All()
	require.Len(t, entries, 1)
	fields := entries[0].ContextMap()
	require.Equal(t, int64(a.ID), fields["account_id"])
	require.Equal(t, "gemini-4-neon", fields["requested_model"])
	require.Equal(t, "gemini-4-neon-xhigh", fields["upstream_model"])
	require.Equal(t, "streamGenerateContent", fields["action"])
	require.Equal(t, "agent", fields["request_type"])
	require.Equal(t, int64(http.StatusNotFound), fields["upstream_status_code"])
	require.Equal(t, "up-req-404", fields["upstream_request_id"])
	require.Equal(t, "upload-404", fields["upstream_upload_id"])
	require.Equal(t, rawErrBody, fields["upstream_error_body"])
	require.NotEmpty(t, fields["v1_request_id"])
	require.Contains(t, fields["upstream_url"], "/v1internal:streamGenerateContent")
	for _, key := range []string{"wire_body_bytes", "contents_count"} {
		value, ok := fields[key].(int64)
		require.True(t, ok, "%s must be an int64", key)
		require.Positive(t, value, key)
	}
	for _, v := range fields {
		require.NotContains(t, fmt.Sprint(v), "secret-user-prompt-do-not-log")
	}
}

func TestAntigravityNeonWireFallback(t *testing.T) {
	for _, tc := range []struct{ primary, fallback, wantInitial, wantRetry string }{
		{"gemini-3-flash", "gemini-4-neon", "gemini-3-flash", "gemini-4-neon-medium"},
		{"gemini-4-neon", "gemini-4-neon-high", "gemini-4-neon-medium", "gemini-4-neon-high"},
		{"gemini-4-neon", "gemini-4-neon", "gemini-4-neon-medium", ""},
		{"gemini-4-neon", "gemini-2.5-flash", "gemini-4-neon-medium", ""},
	} {
		t.Run(tc.primary+"/fallback="+tc.fallback, func(t *testing.T) {
			up := &queuedHTTPUpstreamStub{responses: []*http.Response{
				{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"code":404,"message":"model not found"}}`))},
				antigravityCompatSuccessResponse(),
			}}
			s := newAntigravityCompatServiceWithSettings(config.GatewayConfig{}, up, map[string]string{SettingKeyEnableModelFallback: "true", SettingKeyFallbackModelAntigravity: tc.fallback})
			a := newAntigravityCompatAccount(AccountTypeOAuth)
			a.Credentials["model_mapping"] = map[string]any{tc.primary: tc.primary}
			body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"medium"}}}`)
			c, _ := newAntigravityCompatContext(http.MethodPost, "/", body)
			result, err := s.ForwardGemini(context.Background(), c, a, tc.primary, "generateContent", false, body, false)
			require.NotEmpty(t, up.requestBodies)
			require.Equal(t, tc.wantInitial, gjson.GetBytes(up.requestBodies[0], "model").String())
			if tc.wantRetry == "" {
				require.Error(t, err)
				require.Len(t, up.requestBodies, 1)
				require.Equal(t, tc.wantInitial, c.GetString(OpsUpstreamModelKey))
				return
			}
			require.NoError(t, err)
			require.Len(t, up.requestBodies, 2)
			require.Equal(t, tc.wantRetry, gjson.GetBytes(up.requestBodies[1], "model").String())
			require.Equal(t, tc.wantRetry, result.UpstreamModel)
		})
	}
}
