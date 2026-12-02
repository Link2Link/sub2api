package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNeonAndHydrogenGenerationConfig(t *testing.T) {
	for _, family := range []string{"gemini-4-neon", "gemini-4-hydrogen"} {
		for _, tier := range []string{"low", "medium", "high", "xhigh"} {
			t.Run(family+"-"+tier, func(t *testing.T) {
				model := family + "-" + tier
				temperature, topP, topK := 0.1, 0.2, 3
				body, err := TransformClaudeToGeminiWithOptions(&ClaudeRequest{Model: family, Messages: []ClaudeMessage{{Role: "user", Content: json.RawMessage(`"test"`)}}, MaxTokens: 2048, Temperature: &temperature, TopP: &topP, TopK: &topK, Thinking: &ThinkingConfig{Type: "enabled", BudgetTokens: 30000}}, "project", model, TransformOptions{})
				require.NoError(t, err)
				var req V1InternalRequest
				require.NoError(t, json.Unmarshal(body, &req))
				cfg := req.Request.GenerationConfig
				require.Equal(t, 2048, cfg.MaxOutputTokens)
				require.Nil(t, cfg.StopSequences)
				require.Nil(t, cfg.Temperature)
				require.Nil(t, cfg.TopP)
				require.Nil(t, cfg.TopK)
				require.True(t, cfg.ThinkingConfig.IncludeThoughts)
				require.NotContains(t, string(body), "thinkingBudget")
			})
		}
	}
	require.False(t, IsGeminiReasoningModel("gemini-4-neonatal-high"))
}
func TestNeonParallelSignaturesAndSignedText(t *testing.T) {
	parts, _, err := buildParts(json.RawMessage(`[{"type":"tool_use","name":"lookup","input":{}},{"type":"tool_use","name":"query","input":{},"signature":"skip_thought_signature_validator"},{"type":"tool_use","name":"fetch","input":{},"signature":"real"}]`), map[string]string{}, true, false)
	require.NoError(t, err)
	require.Len(t, parts, 3)
	require.Equal(t, DummyThoughtSignature, parts[0].ThoughtSignature)
	require.Empty(t, parts[1].ThoughtSignature)
	require.Equal(t, "real", parts[2].ThoughtSignature)
	p := NewStreamingProcessor("gemini-4-neon")
	p.ProcessLine(`data: {"candidates":[{"content":{"parts":[{"text":"answer","thoughtSignature":"real"}]}}]}`)
	require.True(t, p.HasContent())
}
