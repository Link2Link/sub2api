package service

import (
	"strings"

	"github.com/tidwall/gjson"
)

// extractGeminiReasoningEffortFromBody reads only an explicit level from the
// forwarded Gemini request. A budget or an omitted level does not define a
// billing level, even when the upstream model enables thinking by default.
func extractGeminiReasoningEffortFromBody(body []byte) *string {
	config := gjson.GetBytes(body, "generationConfig")
	if !config.Exists() {
		config = gjson.GetBytes(body, "generation_config")
	}
	thinking := config.Get("thinkingConfig")
	if !thinking.Exists() {
		thinking = config.Get("thinking_config")
	}
	level := thinking.Get("thinkingLevel")
	if !level.Exists() {
		level = thinking.Get("thinking_level")
	}
	effort := strings.ToLower(strings.TrimSpace(level.String()))
	switch effort {
	case "minimal", "low", "medium", "high":
		return &effort
	default:
		return nil
	}
}

// Antigravity encodes a selected tier in the wire model. When a caller asks for
// a level, charge the level actually served (including tier fallback). Budgets
// and implicit upstream defaults retain the existing base-price contract.
func antigravityNativeReasoningEffort(body []byte, wireModel string) *string {
	if !strings.HasPrefix(wireModel, "gemini-") || !geminiModelNameCarriesThinkingTier(wireModel) {
		return extractGeminiReasoningEffortFromBody(body)
	}
	root := gjson.ParseBytes(body)
	tc := agField(agField(root, "generationConfig", "generation_config"), "thinkingConfig", "thinking_config")
	if thinkingLevelFromEffort(agField(tc, "thinkingLevel", "thinking_level").String()) == "" {
		return nil
	}
	for _, suffix := range geminiThinkingVariantSuffixes {
		if strings.HasSuffix(wireModel, suffix) {
			tier := strings.TrimPrefix(suffix, "-")
			switch tier {
			case "extra-low":
				tier = "minimal"
			case "tiered":
				return nil
			}
			return &tier
		}
	}
	return nil
}
