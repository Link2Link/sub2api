package service

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAntigravityNeonMessagesToolReplaySignatureRetry(t *testing.T) {
	const request = `{"model":"neon-alias","stream":true,"max_tokens":4096,"thinking":{"type":"enabled","budget_tokens":1024},"tools":[{"name":"status","input_schema":{"type":"object"}}],"messages":[
		{"role":"user","content":"check status"},
		{"role":"assistant","content":[{"type":"thinking","thinking":"PRIOR_PLAN","signature":"old-thought"},{"type":"text","text":"visible preamble"},{"type":"tool_use","id":"call_1","name":"status","input":{"thoughtSignature":"keep argument"},"signature":"old-call"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"tool output"}]}]}`
	for _, rejections := range []int{1, 2} {
		t.Run(fmt.Sprintf("signature_errors=%d", rejections), func(t *testing.T) {
			up := &queuedHTTPUpstreamStub{}
			for range rejections {
				up.responses = append(up.responses, &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"Corrupted thought signature."}}`))})
			}
			success := antigravityCompatSuccessResponse()
			success.Body = io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"NEXT_PLAN"},{"text":"ready"}]},"finishReason":"STOP"}]}}` + "\n\n"))
			up.responses = append(up.responses, success)
			svc := newAntigravityCompatService(config.GatewayConfig{}, up)
			account := newAntigravityCompatAccount(AccountTypeOAuth)
			account.Credentials["model_mapping"] = map[string]any{"neon-alias": "gemini-4-neon"}
			c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/messages", []byte(request))
			_, err := svc.Forward(c.Request.Context(), c, account, []byte(request), false)
			require.NoError(t, err)
			require.Len(t, up.requestBodies, rejections+1)
			for _, retry := range up.requestBodies[1:] {
				require.True(t, gjson.GetBytes(retry, "request.generationConfig.thinkingConfig.includeThoughts").Bool())
				require.NotContains(t, string(retry), "PRIOR_PLAN")
				require.NotContains(t, string(retry), "old-call")
				require.Contains(t, string(retry), "visible preamble")
				require.Contains(t, string(retry), "tool output")
			}
			turns := gjson.GetBytes(up.requestBodies[1], "request.contents").Array()
			call := turns[len(turns)-2].Get(`parts.#(functionCall.name=="status")`)
			require.Equal(t, geminiDummyThoughtSignature, call.Get("thoughtSignature").String())
			require.Equal(t, "keep argument", call.Get("functionCall.args.thoughtSignature").String())
			require.Equal(t, "call_1", turns[len(turns)-1].Get("parts.0.functionResponse.id").String())
			var thinking, text string
			for _, event := range collectSSEDataPayloads(t, rec.Body.String()) {
				thinking += gjson.Get(event, "delta.thinking").String()
				text += gjson.Get(event, "delta.text").String()
			}
			require.Equal(t, "NEXT_PLAN", thinking)
			require.Equal(t, "ready", text)
		})
	}
}

func TestAntigravityAPIKeyChatToolReplayKeepsVisibleText(t *testing.T) {
	body := []byte(`{"model":"gemini-4-neon","messages":[{"role":"user","content":"check"},{"role":"assistant","reasoning_content":"PRIOR_PLAN","content":[{"type":"thinking","thinking":"BLOCK_PLAN"},{"type":"text","text":"literal <thinking>example</thinking>"}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"status","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"OK"}]}`)
	const reply = `event: message_start
data: {"type":"message_start","message":{"type":"message","role":"assistant","content":[]}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"NEXT_PLAN"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"ready"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

event: message_stop
data: {"type":"message_stop"}

`
	up := &queuedHTTPUpstreamStub{responses: []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply))}}}
	svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
	account := newAntigravityCompatAccount(AccountTypeAPIKey)
	account.Credentials["api_key"] = "test-key"
	account.Credentials["base_url"] = "https://antigravity.example.test"
	c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/chat/completions", body)
	_, err := svc.ForwardAsChatCompletions(c.Request.Context(), c, account, body, nil)
	require.NoError(t, err)
	msg := gjson.GetBytes(rec.Body.Bytes(), "choices.0.message")
	require.Equal(t, "NEXT_PLAN", msg.Get("reasoning_content").String())
	require.Equal(t, "ready", msg.Get("content").String())
	require.Len(t, up.requestBodies, 1)
	turns := gjson.GetBytes(up.requestBodies[0], "messages")
	require.NotContains(t, turns.Raw, "PRIOR_PLAN")
	require.NotContains(t, turns.Raw, "BLOCK_PLAN")
	require.Equal(t, "literal <thinking>example</thinking>", turns.Get("1.content.0.text").String())
	require.Equal(t, "status", turns.Get("1.content.1.name").String())
	require.Equal(t, "OK", turns.Get("2.content.0.content").String())
}
