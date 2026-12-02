package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func agFixture(frames ...string) *http.Response {
	var b strings.Builder
	for _, frame := range frames {
		fmt.Fprintf(&b, "data: %s\n\n", frame)
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(b.String()))}
}

const agFirstLeg = `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"first segment"}]},"finish_reason":"CONTINUATION","continuation_token":"resume-secret"}],"usageMetadata":{"promptTokenCount":40,"cachedContentTokenCount":10,"candidatesTokenCount":3,"thoughtsTokenCount":2}},"modelVersion":"gemini-4-neon"}`
const agToolLeg = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","id":"call-1","args":{"q":"second segment"}},"thoughtSignature":"signature"}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":4}}`
const agTailUsage = `{"usageMetadata":{"candidatesTokenCount":6,"thoughtsTokenCount":1}}`

func forwardAntigravityFixture(t *testing.T, protocol string, stream bool, upstream HTTPUpstream) (*ForwardResult, string, bool, int, error) {
	t.Helper()
	model := "gemini-4-neon"
	svc := newAntigravityCompatService(config.GatewayConfig{}, upstream)
	account := newAntigravityCompatAccount(AccountTypeOAuth)
	account.Credentials["model_mapping"] = map[string]any{model: model}
	c, rec := newAntigravityCompatContext(http.MethodPost, "/", nil)
	msg := []byte(fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":"test"}]}`, model, stream))
	ctx := c.Request.Context()
	var result *ForwardResult
	var err error
	switch protocol {
	case "chat":
		result, err = svc.ForwardAsChatCompletions(ctx, c, account, msg, nil)
	case "messages":
		result, err = svc.Forward(ctx, c, account, msg, false)
	case "responses":
		result, err = svc.ForwardAsResponses(ctx, c, account, []byte(fmt.Sprintf(`{"model":%q,"stream":%t,"input":"test"}`, model, stream)), nil)
	case "gemini":
		result, err = svc.ForwardGemini(ctx, c, account, model, "generateContent", stream, []byte(`{"contents":[{"role":"user","parts":[{"text":"test"}]}]}`), false)
	default:
		t.Fatalf("unknown protocol %s", protocol)
	}
	return result, rec.Body.String(), c.Writer.Written(), rec.Code, err
}

func TestAntigravityContinuationAllEntrypoints(t *testing.T) {
	for _, protocol := range []string{"chat", "messages", "responses", "gemini"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", protocol, stream), func(t *testing.T) {
				upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{agFixture(agFirstLeg), agFixture(agToolLeg, agTailUsage)}}
				result, wire, _, status, err := forwardAntigravityFixture(t, protocol, stream, upstream)
				require.NoError(t, err)
				require.Equal(t, 200, status)
				require.Contains(t, wire, "first segment")
				require.Contains(t, wire, "second segment")
				require.NotContains(t, wire, "CONTINUATION")
				require.NotContains(t, wire, "resume-secret")
				require.Contains(t, wire, "lookup")
				require.Equal(t, 30, result.Usage.InputTokens)
				require.Equal(t, 10, result.Usage.CacheReadInputTokens)
				require.Equal(t, 12, result.Usage.OutputTokens)
				require.Equal(t, "gemini-4-neon-high", result.UpstreamModel)
				if stream {
					switch protocol {
					case "chat":
						require.Equal(t, 1, strings.Count(wire, "data: [DONE]"))
						require.Equal(t, 1, strings.Count(wire, `"finish_reason":"tool_calls"`))
					case "messages":
						require.Equal(t, 1, strings.Count(wire, "event: message_stop"))
						require.Equal(t, 1, strings.Count(wire, `"type":"tool_use"`))
						require.Contains(t, wire, `"output_tokens":12`)
					case "responses":
						require.Equal(t, 1, strings.Count(wire, "event: response.completed"))
						require.Contains(t, wire, `"output_tokens":12`)
					case "gemini":
						require.Equal(t, 1, strings.Count(wire, `"finishReason":"STOP"`))
						require.Equal(t, 1, strings.Count(wire, `"functionCall"`))
					}
				}
				require.Len(t, upstream.requestBodies, 2)
				var a, b map[string]any
				require.NoError(t, json.Unmarshal(upstream.requestBodies[0], &a))
				require.NoError(t, json.Unmarshal(upstream.requestBodies[1], &b))
				require.NotEqual(t, a["requestId"], b["requestId"])
				b["requestId"] = a["requestId"]
				request, ok := b["request"].(map[string]any)
				require.True(t, ok)
				require.Equal(t, "resume-secret", request["continuationToken"])
				delete(request, "continuationToken")
				require.Equal(t, a, b)
			})
		}
	}
}

func TestAntigravityZeroOutputAllEntrypoints(t *testing.T) {
	const shell = `{"response":{"candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"opaque"}]}}],"usageMetadata":{"promptTokenCount":5}}}`
	const thought = `{"candidates":[{"content":{"parts":[{"thought":true,"text":"planning"}]}}]}`
	for _, protocol := range []string{"chat", "messages", "responses", "gemini"} {
		for _, reason := range []string{"", "STOP", "MALFORMED_FUNCTION_CALL", "MALFORMED_RESPONSE", "UNEXPECTED_TOOL_CALL"} {
			for _, stream := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/%t", protocol, reason, stream), func(t *testing.T) {
					frames := []string{shell}
					if reason != "" {
						frames = append(frames, fmt.Sprintf(`{"candidates":[{"finishReason":%q}]}`, reason))
					}
					_, wire, written, _, err := forwardAntigravityFixture(t, protocol, stream, &queuedHTTPUpstreamStub{responses: []*http.Response{agFixture(frames...)}})
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, 1, failover.SameAccountRetryMax)
					require.True(t, failover.RequestScopedTransient)
					require.False(t, written)
					require.Empty(t, wire)
				})
			}
		}
		t.Run(protocol+"/after-thought", func(t *testing.T) {
			_, wire, _, _, err := forwardAntigravityFixture(t, protocol, true, &queuedHTTPUpstreamStub{responses: []*http.Response{agFixture(thought, `{"response":{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}}`)}})
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.NotErrorAs(t, err, &failover)
			require.Contains(t, wire, "planning")
			require.Contains(t, wire, "MALFORMED_FUNCTION_CALL")
			for _, success := range []string{"[DONE]", "event: response.completed", "event: message_stop", `"finish_reason":"stop"`} {
				require.NotContains(t, wire, success)
			}
		})
	}
}

func TestAntigravityContinuationFailureBoundaries(t *testing.T) {
	type scenario struct {
		name    string
		legs    []*http.Response
		calls   int
		want    string
		success bool
	}
	cases := []scenario{
		{"missing token", []*http.Response{agFixture(`{"candidates":[{"finishReason":"CONTINUATION","content":{"parts":[{"text":"prefix"}]}}]}`)}, 1, "missing or repeated", false},
		{"repeated token", []*http.Response{agFixture(agFirstLeg), agFixture(agFirstLeg)}, 2, "missing or repeated", false},
		{"empty later leg", []*http.Response{agFixture(agFirstLeg), agFixture(`{"usageMetadata":{"promptTokenCount":1}}`)}, 2, "empty Antigravity continuation", false},
		{"explicit budget", []*http.Response{agFixture(agFirstLeg), {StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"status":"INVALID_ARGUMENT","message":"max_output_tokens has already been exhausted"}}`))}}, 2, `"finish_reason":"length"`, true},
		{"forbidden", []*http.Response{agFixture(agFirstLeg), {StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{"error":{"status":"PERMISSION_DENIED"}}`))}}, 2, "HTTP 403", false},
		{"capacity retry", []*http.Response{agFixture(agFirstLeg), {StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{"error":{"status":"UNAVAILABLE"}}`))}, agFixture(agToolLeg)}, 3, "lookup", true},
		{"in-band error after finish", []*http.Response{agFixture(agToolLeg, `{"error":{"code":429}}`)}, 1, "upstream error", false},
		{"read error after tool", []*http.Response{agFixture(agFirstLeg), {StatusCode: 200, Body: &antigravityCompatErrorReader{data: []byte("data: " + agToolLeg + "\n\n"), err: io.ErrUnexpectedEOF}}}, 2, "continuation stream failed", false},
	}
	var legs []*http.Response
	for i := 0; i < antigravityMaxLegs; i++ {
		legs = append(legs, agFixture(strings.ReplaceAll(agFirstLeg, "resume-secret", fmt.Sprintf("token-%d", i))))
	}
	cases = append(cases, scenario{"cap", legs, 32, `"finish_reason":"length"`, true})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := &queuedHTTPUpstreamStub{responses: tc.legs}
			_, wire, _, _, err := forwardAntigravityFixture(t, "chat", true, u)
			if tc.success {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.NotContains(t, wire, "[DONE]")
			}
			require.Contains(t, wire, tc.want)
			require.Equal(t, tc.calls, u.callCount)
		})
	}
}

func TestAntigravityCancelWhileOpeningContinuation(t *testing.T) {
	svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
	c, _ := newAntigravityCompatContext(http.MethodPost, "/", nil)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	resp := agFixture(agFirstLeg)
	entered, exited := make(chan struct{}), make(chan struct{})
	resp.Body = &antigravityLegSource{ReadCloser: resp.Body, next: func(ctx context.Context, _ string) (*http.Response, error) {
		defer close(exited)
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.handleResponsesStreamingFromAntigravity(c, resp, time.Now(), "neon")
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("missing continuation")
	}
	cancel()
	for _, ch := range []chan struct{}{exited, done} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("continuation survived cancellation")
		}
	}
}

func TestAntigravityHistoryRepairPreservesToolArguments(t *testing.T) {
	body := []byte(`{"contents":[{"role":"model","parts":[{"text":"thought","thought":true,"thoughtSignature":"stale"},{"functionCall":{"name":"read","args":{"thoughtSignature":"user-data"}},"thoughtSignature":"stale"},{"functionCall":{"name":"list","args":{}},"thoughtSignature":"stale"}]}],"tools":[{"functionDeclarations":[{"name":"read","parameters":{"properties":{"thoughtSignature":{"type":"string"}}}}]}]}`)
	out, changed := repairAntigravityHistorySignatures(body)
	require.True(t, changed)
	parts := gjson.GetBytes(out, "contents.0.parts").Array()
	require.False(t, parts[0].Get("thoughtSignature").Exists())
	require.Equal(t, geminiDummyThoughtSignature, parts[1].Get("thoughtSignature").Str)
	require.False(t, parts[2].Get("thoughtSignature").Exists())
	require.Equal(t, "user-data", parts[1].Get("functionCall.args.thoughtSignature").Str)
	require.Equal(t, gjson.GetBytes(body, "tools").Raw, gjson.GetBytes(out, "tools").Raw)
	_, changed = repairAntigravityHistorySignatures(out)
	require.False(t, changed)
}

func TestAntigravityTierAndParallelToolsOnWire(t *testing.T) {
	svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
	body := []byte(`{"generation_config":{"thinking_config":{"thinking_budget":5,"include_thoughts":true}},"contents":[{"role":"model","parts":[{"functionCall":{"name":"one"}},{"functionCall":{"name":"two"},"thoughtSignature":"skip_thought_signature_validator"},{"functionCall":{"name":"three"},"thoughtSignature":"real"}]}]}`)
	require.Equal(t, "low", geminiThinkingLevelFromBody(body))
	got, err := svc.wrapV1InternalRequest("p", "gemini-4-neon-low", ensureGeminiFunctionCallThoughtSignatures(body))
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(got, "request.generation_config.thinking_config.thinking_budget").Exists())
	require.True(t, gjson.GetBytes(got, "request.generation_config.thinking_config.include_thoughts").Bool())
	parts := gjson.GetBytes(got, "request.contents.0.parts").Array()
	require.Equal(t, geminiDummyThoughtSignature, parts[0].Get("thoughtSignature").Str)
	require.False(t, parts[1].Get("thoughtSignature").Exists())
	require.Equal(t, "real", parts[2].Get("thoughtSignature").Str)
}
