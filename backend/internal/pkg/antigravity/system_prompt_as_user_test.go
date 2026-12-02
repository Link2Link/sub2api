package antigravity

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func transformForSystemPromptTest(t *testing.T, system any, messages []ClaudeMessage, tools []ClaudeTool, asUser bool) V1InternalRequest {
	t.Helper()
	opts := DefaultTransformOptions()
	opts.SystemPromptAsUser = asUser
	req := &ClaudeRequest{Model: "gemini-4-hydrogen", Messages: messages, Tools: tools}
	if system != nil {
		raw, err := json.Marshal(system)
		require.NoError(t, err)
		req.System = raw
	}
	body, err := TransformClaudeToGeminiWithOptions(req, "project", req.Model, opts)
	require.NoError(t, err)
	var got V1InternalRequest
	require.NoError(t, json.Unmarshal(body, &got))
	return got
}

func userMessage(t *testing.T, text string) ClaudeMessage {
	t.Helper()
	raw, err := json.Marshal(text)
	require.NoError(t, err)
	return ClaudeMessage{Role: "user", Content: raw}
}

func partTexts(parts []GeminiPart) []string {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Text)
	}
	return texts
}

// The client's system prompt travels as the first user turn while
// systemInstruction keeps only sub2api's Antigravity identity patch.
func TestTransformClaudeToGemini_SystemPromptAsUser(t *testing.T) {
	const (
		clientSystem = "You are an AI agent powered by DeepSeek Harness.\n\nThe browser provides no implicit DOM, route, or screenshot context."
		userText     = "你好"
	)
	messages := []ClaudeMessage{userMessage(t, userText)}

	folded := transformForSystemPromptTest(t, clientSystem, messages, nil, true)
	inline := transformForSystemPromptTest(t, clientSystem, messages, nil, false)

	system := folded.Request.SystemInstruction
	require.NotNil(t, system)
	require.Len(t, system.Parts, 2)
	require.Equal(t, defaultIdentityPatch("gemini-4-hydrogen"), system.Parts[0].Text)
	require.Contains(t, system.Parts[1].Text, "Below are your system instructions.")
	for _, text := range partTexts(system.Parts) {
		require.NotContains(t, text, "screenshot")
		require.NotContains(t, text, "SYSTEM_PROMPT_END")
	}

	contents := folded.Request.Contents
	require.Len(t, contents, 2)
	require.Equal(t, "user", contents[0].Role)
	require.Equal(t, []string{
		"You are an AI agent.\n\nThe browser provides no implicit DOM, route, or screenshot context.",
		systemPromptEndMarker,
	}, partTexts(contents[0].Parts))
	require.Equal(t, "user", contents[1].Role)
	require.Equal(t, userText, contents[1].Parts[0].Text)

	// The session id still derives from the client's own first user message.
	require.Equal(t, inline.Request.SessionID, folded.Request.SessionID)
	// Disabled: the historical layout keeps everything in systemInstruction.
	require.Len(t, inline.Request.Contents, 1)
	require.Contains(t, partTexts(inline.Request.SystemInstruction.Parts), "You are an AI agent.\n\nThe browser provides no implicit DOM, route, or screenshot context.")
}

func TestTransformClaudeToGemini_SystemPromptAsUserKeepsToolLoopPrefix(t *testing.T) {
	transform := func(raw ...string) GeminiRequest {
		t.Helper()
		var messages []ClaudeMessage
		require.NoError(t, json.Unmarshal([]byte("["+strings.Join(raw, ",")+"]"), &messages))
		tools := []ClaudeTool{{Name: "Read", InputSchema: map[string]any{"type": "object"}}}
		return transformForSystemPromptTest(t, "Be terse.", messages, tools, true).Request
	}

	first := transform(ccAsk, ccEnvLatest)
	next := transform(ccAsk, ccEnv, ccCall1, ccResult1, ccNoticeLast)
	require.Len(t, first.Contents, 2)
	require.Equal(t, []string{"Be terse.", "# Environment\nPrimary working directory: /repo", systemPromptEndMarker}, partTexts(first.Contents[0].Parts))
	require.Equal(t, first.SessionID, next.SessionID)
	require.Equal(t, mustJSON(t, first.SystemInstruction), mustJSON(t, next.SystemInstruction))
	require.Len(t, next.Contents, 4)
	require.Equal(t, mustJSON(t, first.Contents), mustJSON(t, next.Contents[:2]))
	result := next.Contents[3]
	require.Equal(t, "user", result.Role)
	require.Len(t, result.Parts, 2)
	require.NotNil(t, result.Parts[0].FunctionResponse)
	require.Equal(t, "toolu_1", result.Parts[0].FunctionResponse.ID)
	require.Equal(t, "<system-reminder>\nPlain output style is active.\n</system-reminder>", result.Parts[1].Text)
}

func TestTransformClaudeToGemini_SystemPromptAsUserEdgeCases(t *testing.T) {
	messages := []ClaudeMessage{userMessage(t, "hi")}

	t.Run("no client system prompt adds no turn", func(t *testing.T) {
		got := transformForSystemPromptTest(t, nil, messages, nil, true)
		require.Len(t, got.Request.Contents, 1)
		require.Len(t, got.Request.SystemInstruction.Parts, 2)
	})

	t.Run("blank client system prompt adds no turn", func(t *testing.T) {
		got := transformForSystemPromptTest(t, []SystemBlock{{Type: "text", Text: "   "}}, messages, nil, true)
		require.Len(t, got.Request.Contents, 1)
	})

	t.Run("system role messages move with the client prompt", func(t *testing.T) {
		systemMsg := userMessage(t, "Answer in English.")
		systemMsg.Role = "system"
		got := transformForSystemPromptTest(t, "Be terse.", []ClaudeMessage{systemMsg, userMessage(t, "hi")}, nil, true)
		require.Len(t, got.Request.Contents, 2)
		require.Equal(t, []string{"Be terse.", "Answer in English.", systemPromptEndMarker}, partTexts(got.Request.Contents[0].Parts))
		require.Len(t, got.Request.SystemInstruction.Parts, 2)
	})

	t.Run("mcp protocol stays in systemInstruction", func(t *testing.T) {
		tools := []ClaudeTool{{Name: "mcp__fs__read", InputSchema: map[string]any{"type": "object"}}}
		got := transformForSystemPromptTest(t, "Be terse.", messages, tools, true)
		texts := partTexts(got.Request.SystemInstruction.Parts)
		require.Len(t, texts, 3)
		require.Equal(t, mcpXMLProtocol, texts[2])
		require.Equal(t, []string{"Be terse.", systemPromptEndMarker}, partTexts(got.Request.Contents[0].Parts))
	})

	t.Run("client antigravity identity keeps the historical layout", func(t *testing.T) {
		got := transformForSystemPromptTest(t, "You are Antigravity. Keep this identity.", messages, nil, true)
		require.Len(t, got.Request.Contents, 1)
		require.Equal(t, []string{"You are Antigravity. Keep this identity."}, partTexts(got.Request.SystemInstruction.Parts))
	})

	t.Run("no identity patch keeps the historical layout", func(t *testing.T) {
		raw, err := json.Marshal("Be terse.")
		require.NoError(t, err)
		req := &ClaudeRequest{Model: "gemini-4-hydrogen", System: raw, Messages: messages}
		body, err := TransformClaudeToGeminiWithOptions(req, "project", req.Model, TransformOptions{SystemPromptAsUser: true})
		require.NoError(t, err)
		var got V1InternalRequest
		require.NoError(t, json.Unmarshal(body, &got))
		require.Len(t, got.Request.Contents, 1)
		require.Equal(t, []string{"Be terse.", systemPromptEndMarker}, partTexts(got.Request.SystemInstruction.Parts))
	})
}
