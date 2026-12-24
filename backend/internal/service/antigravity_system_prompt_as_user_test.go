package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const dshSystemPrompt = "You are an AI agent powered by DeepSeek Harness.\n\nThe browser provides no implicit DOM, route, or screenshot context."

func TestFoldAntigravityClientSystemInstruction(t *testing.T) {
	identity := antigravity.GetDefaultIdentityPatch()
	tests := []struct {
		name     string
		request  map[string]any
		system   []any // expected systemInstruction.parts; nil = request unchanged
		contents []any // expected contents
	}{
		{
			name: "client parts move to a leading user turn",
			request: map[string]any{
				"systemInstruction": map[string]any{"parts": []any{
					map[string]any{"text": identity},
					map[string]any{"text": "Be terse."},
					map[string]any{"text": "  "},
					map[string]any{},
					map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "AA=="}},
				}},
				"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}},
			},
			system: []any{map[string]any{"text": identity}},
			contents: []any{
				map[string]any{"role": "user", "parts": []any{
					map[string]any{"text": "Be terse."},
					map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "AA=="}},
				}},
				map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}},
			},
		},
		{
			name: "snake case instruction is client text too",
			request: map[string]any{
				"systemInstruction":  map[string]any{"parts": []any{map[string]any{"text": identity}}},
				"system_instruction": map[string]any{"parts": map[string]any{"text": "Be terse."}},
			},
			system: []any{map[string]any{"text": identity}},
			contents: []any{
				map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Be terse."}}},
			},
		},
		{
			name: "only blank client parts leave contents untouched",
			request: map[string]any{
				"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": identity}, map[string]any{"text": ""}}},
				"contents":          []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}},
			},
			system:   []any{map[string]any{"text": identity}},
			contents: []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}},
		},
		{
			name: "client antigravity identity is kept as is",
			request: map[string]any{
				"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": "You are Antigravity."}, map[string]any{"text": "Be terse."}}},
				"contents":          []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}},
			},
		},
		{
			name: "malformed contents is kept as is",
			request: map[string]any{
				"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": identity}, map[string]any{"text": "Be terse."}}},
				"contents":          "oops",
			},
		},
		{
			name:    "no systemInstruction",
			request: map[string]any{"contents": []any{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(tt.request)
			require.NoError(t, err)
			got, err := foldAntigravityClientSystemInstruction(body)
			require.NoError(t, err)
			if tt.system == nil {
				require.JSONEq(t, string(body), string(got))
				return
			}
			var request map[string]any
			require.NoError(t, json.Unmarshal(got, &request))
			systemInstruction, ok := request["systemInstruction"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, tt.system, systemInstruction["parts"])
			require.Equal(t, tt.contents, request["contents"])
			require.NotContains(t, request, "system_instruction")
		})
	}
}

// End to end through both Antigravity request builders: gemini-* models take the
// Gemini compat path, claude-* models the Claude transformer.
func TestAntigravitySystemPromptAsUserForwardsClientPromptAsUserTurn(t *testing.T) {
	for _, model := range []string{"gemini-3.1-pro-high", "claude-sonnet-4-6"} {
		for _, asUser := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/as_user=%t", model, asUser), func(t *testing.T) {
				body, err := json.Marshal(map[string]any{
					"model":      model,
					"max_tokens": 128,
					"messages": []map[string]any{
						{"role": "system", "content": dshSystemPrompt},
						{"role": "user", "content": "你好"},
					},
				})
				require.NoError(t, err)
				var forwarded []byte
				upstream := &queuedHTTPUpstreamStub{
					responses: []*http.Response{antigravityCompatSuccessResponse()},
					onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						forwarded, err = readUpstreamRequestBody(req)
						require.NoError(t, err)
					},
				}
				settings := systemPromptAsUserSettings(asUser)
				if asUser {
					settings = nil // enabled by default
				}
				svc := newAntigravityCompatServiceWithSettings(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream, settings)
				c, _ := newAntigravityCompatContext(http.MethodPost, "/v1/chat/completions", body)
				_, err = svc.ForwardAsChatCompletions(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), body, nil)
				require.NoError(t, err)

				systemText := gjson.GetBytes(forwarded, "request.systemInstruction.parts").Raw
				require.Contains(t, systemText, "You are Antigravity")
				require.NotContains(t, systemText, "DeepSeek Harness")
				if !asUser {
					require.Contains(t, systemText, "screenshot")
					require.Equal(t, "你好", gjson.GetBytes(forwarded, "request.contents.0.parts.0.text").String())
					return
				}
				require.NotContains(t, systemText, "screenshot")
				require.Equal(t, "user", gjson.GetBytes(forwarded, "request.contents.0.role").String())
				leading := gjson.GetBytes(forwarded, "request.contents.0.parts.0.text").String()
				require.Contains(t, leading, "You are an AI agent.")
				require.Contains(t, leading, "screenshot")
				require.NotContains(t, leading, "DeepSeek Harness")
				require.Equal(t, "你好", gjson.GetBytes(forwarded, "request.contents.1.parts.0.text").String())
			})
		}
	}
}

func TestSettingServiceAntigravitySystemPromptAsUserDefaultsOn(t *testing.T) {
	t.Cleanup(func() { gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{}) })
	for _, tt := range []struct {
		values map[string]string
		want   bool
	}{
		{values: nil, want: true},
		{values: map[string]string{SettingKeyAntigravitySystemPromptAsUser: ""}, want: true},
		{values: map[string]string{SettingKeyAntigravitySystemPromptAsUser: "true"}, want: true},
		{values: map[string]string{SettingKeyAntigravitySystemPromptAsUser: "false"}, want: false},
	} {
		gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{})
		svc := NewSettingService(&antigravitySettingRepoStub{values: tt.values}, &config.Config{})
		require.Equal(t, tt.want, svc.IsAntigravitySystemPromptAsUserEnabled(context.Background()), "values=%v", tt.values)
	}
}

// End to end: the client's reasoning effort selects the upstream tier for bare
// unified-family model names on every compatibility entrypoint.
func TestAntigravityTierModelFollowsReasoningEffort(t *testing.T) {
	account := newAntigravityCompatAccount(AccountTypeOAuth)
	account.Credentials["model_mapping"] = map[string]any{
		"gemini-4-hydrogen": "gemini-4-hydrogen",
		"claude-opus-5-5":   "claude-opus-5-5",
	}
	tests := []struct {
		name     string
		protocol string
		body     map[string]any
		want     string
	}{
		{"chat xhigh", "chat", map[string]any{"model": "gemini-4-hydrogen", "reasoning_effort": "xhigh"}, "gemini-4-hydrogen-xhigh"},
		{"chat low", "chat", map[string]any{"model": "gemini-4-hydrogen", "reasoning_effort": "low"}, "gemini-4-hydrogen-low"},
		{"chat no effort", "chat", map[string]any{"model": "gemini-4-hydrogen"}, "gemini-4-hydrogen-high"},
		{"responses medium", "responses", map[string]any{"model": "gemini-4-hydrogen", "reasoning": map[string]any{"effort": "medium"}}, "gemini-4-hydrogen-medium"},
		{"messages effort low", "messages", map[string]any{"model": "gemini-4-hydrogen", "output_config": map[string]any{"effort": "low"}}, "gemini-4-hydrogen-low"},
		{"messages budget", "messages", map[string]any{"model": "gemini-4-hydrogen", "max_tokens": 16000, "thinking": map[string]any{"type": "enabled", "budget_tokens": 4000}}, "gemini-4-hydrogen-medium"},
		{"claude opus chat low", "chat", map[string]any{"model": "claude-opus-5-5", "reasoning_effort": "low"}, "claude-opus-5-5-low"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := tt.body
			if _, ok := request["max_tokens"]; !ok {
				request["max_tokens"] = 128
			}
			switch tt.protocol {
			case "responses":
				request["input"] = "hi"
			default:
				request["messages"] = []map[string]any{{"role": "user", "content": "hi"}}
			}
			body, err := json.Marshal(request)
			require.NoError(t, err)
			var forwarded []byte
			upstream := &queuedHTTPUpstreamStub{
				responses: []*http.Response{antigravityCompatSuccessResponse()},
				onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
					forwarded, err = readUpstreamRequestBody(req)
					require.NoError(t, err)
				},
			}
			svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
			c, _ := newAntigravityCompatContext(http.MethodPost, "/v1/"+tt.protocol, body)
			switch tt.protocol {
			case "chat":
				_, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
			case "responses":
				_, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
			case "messages":
				_, err = svc.Forward(context.Background(), c, account, body, false)
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, gjson.GetBytes(forwarded, "model").String())
			// The tier travels in the model id; no competing thinkingLevel is sent.
			require.False(t, gjson.GetBytes(forwarded, "request.generationConfig.thinkingConfig.thinkingLevel").Exists())
		})
	}
}
