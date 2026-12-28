package service

import (
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
)

func configuredMinOutputTokens(cfg *config.Config) int {
	if cfg != nil && cfg.Gateway.MinOutputTokens >= 16 {
		return cfg.Gateway.MinOutputTokens
	}
	return apicompat.DefaultMinMaxOutputTokens
}

func chatCompletionsToResponses(cfg *config.Config, req *apicompat.ChatCompletionsRequest) (*apicompat.ResponsesRequest, error) {
	return apicompat.ChatCompletionsToResponsesWithMinOutputTokens(req, configuredMinOutputTokens(cfg))
}

// geminiChatCompletionsToResponses consumes a decoded Chat request before forwarding to Gemini
// or Antigravity. Chat reasoning summaries have no upstream thought signature.
// Omit them on replay so the generic bridge cannot turn them into visible
// <thinking> text. Literal text and tool call/result messages remain intact.
func geminiChatCompletionsToResponses(cfg *config.Config, req *apicompat.ChatCompletionsRequest) (*apicompat.ResponsesRequest, error) {
	for i := range req.Messages {
		msg := &req.Messages[i]
		if msg.Role == "assistant" {
			msg.ReasoningContent = ""
			msg.Reasoning = ""
			msg.Content = dropChatReasoningContentParts(msg.Content)
		}
	}
	return apicompat.ChatCompletionsToResponsesForGeminiWithMinOutputTokens(req, configuredMinOutputTokens(cfg))
}

func settingServiceConfig(settingService *SettingService) *config.Config {
	if settingService == nil {
		return nil
	}
	return settingService.cfg
}
