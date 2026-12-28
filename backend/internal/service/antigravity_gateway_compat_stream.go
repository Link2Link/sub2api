package service

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
)

type antigravityCompatStreamAdapter interface {
	Emit(*apicompat.AnthropicStreamEvent, *antigravityClientWriter)
	Finalize(*antigravityClientWriter)
	WriteError(*antigravityClientWriter, string)
}

type antigravityChatStreamAdapter struct {
	anthropicState *apicompat.AnthropicEventToResponsesState
	chatState      *apicompat.ResponsesEventToChatState
}

func newAntigravityChatStreamAdapter(model string, includeUsage bool) *antigravityChatStreamAdapter {
	anthropicState := apicompat.NewAnthropicEventToResponsesState()
	anthropicState.Model = model
	chatState := apicompat.NewResponsesEventToChatState()
	chatState.Model = model
	chatState.IncludeUsage = includeUsage
	return &antigravityChatStreamAdapter{
		anthropicState: anthropicState,
		chatState:      chatState,
	}
}

func (a *antigravityChatStreamAdapter) Emit(event *apicompat.AnthropicStreamEvent, writer *antigravityClientWriter) {
	for _, responseEvent := range apicompat.AnthropicEventToResponsesEvents(event, a.anthropicState) {
		a.emitResponseEvent(&responseEvent, writer)
	}
}

func (a *antigravityChatStreamAdapter) Finalize(writer *antigravityClientWriter) {
	for _, responseEvent := range apicompat.FinalizeAnthropicResponsesStream(a.anthropicState) {
		a.emitResponseEvent(&responseEvent, writer)
	}
	for _, chunk := range apicompat.FinalizeResponsesChatStream(a.chatState) {
		if data, err := apicompat.ChatChunkToSSE(chunk); err == nil {
			writer.Write([]byte(data))
		}
	}
	writer.Write([]byte("data: [DONE]\n\n"))
}

func (a *antigravityChatStreamAdapter) WriteError(writer *antigravityClientWriter, reason string) {
	writer.Fprintf("data: {\"error\":{\"message\":%q,\"type\":\"upstream_error\"}}\n\n", reason)
}

func (a *antigravityChatStreamAdapter) emitResponseEvent(event *apicompat.ResponsesStreamEvent, writer *antigravityClientWriter) {
	for _, chunk := range apicompat.ResponsesEventToChatChunks(event, a.chatState) {
		if data, err := apicompat.ChatChunkToSSE(chunk); err == nil {
			writer.Write([]byte(data))
		}
	}
}

type antigravityResponsesStreamAdapter struct {
	anthropicState *apicompat.AnthropicEventToResponsesState
}

func newAntigravityResponsesStreamAdapter(model string) *antigravityResponsesStreamAdapter {
	state := apicompat.NewAnthropicEventToResponsesState()
	state.Model = model
	return &antigravityResponsesStreamAdapter{anthropicState: state}
}

func (a *antigravityResponsesStreamAdapter) Emit(event *apicompat.AnthropicStreamEvent, writer *antigravityClientWriter) {
	for _, responseEvent := range apicompat.AnthropicEventToResponsesEvents(event, a.anthropicState) {
		a.emitResponseEvent(responseEvent, writer)
	}
}

func (a *antigravityResponsesStreamAdapter) Finalize(writer *antigravityClientWriter) {
	for _, responseEvent := range apicompat.FinalizeAnthropicResponsesStream(a.anthropicState) {
		a.emitResponseEvent(responseEvent, writer)
	}
}

func (a *antigravityResponsesStreamAdapter) WriteError(writer *antigravityClientWriter, reason string) {
	writer.Fprintf("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"upstream_error\",\"message\":%q}}\n\n", reason)
}

func (a *antigravityResponsesStreamAdapter) emitResponseEvent(event apicompat.ResponsesStreamEvent, writer *antigravityClientWriter) {
	if data, err := apicompat.ResponsesEventToSSE(event); err == nil {
		writer.Write([]byte(data))
	}
}

type antigravityCompatScanEvent struct {
	line string
	err  error
}

const antigravityCompatPreContentKeepaliveInterval = 30 * time.Second

func observeAntigravityClaudeSSEEvents(c *gin.Context, originalModel string, data []byte) {
	if c == nil || len(data) == 0 || !isClaudeModelName(originalModel) {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		if payload, ok := extractAnthropicSSEDataLine(line); ok {
			MarkClaudeRefusalPayload(c, PlatformAntigravity, []byte(strings.TrimSpace(payload)), nil)
		}
	}
}

func emitAntigravityCompatEvents(c *gin.Context, originalModel string, data []byte, adapter antigravityCompatStreamAdapter, writer *antigravityClientWriter) {
	observeAntigravityClaudeSSEEvents(c, originalModel, data)
	for _, line := range strings.Split(string(data), "\n") {
		if payload, ok := strings.CutPrefix(line, "data:"); ok {
			var event apicompat.AnthropicStreamEvent
			if json.Unmarshal([]byte(payload), &event) == nil {
				adapter.Emit(&event, writer)
			}
		}
	}
}
func (s *AntigravityGatewayService) handleAntigravityCompatStream(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	adapter antigravityCompatStreamAdapter,
	prefix string,
) (*antigravityStreamResult, error) {
	return s.handleAntigravityCompatStreamWithKeepaliveInterval(
		c,
		resp,
		startTime,
		originalModel,
		adapter,
		prefix,
		antigravityCompatPreContentKeepaliveInterval,
		s.antigravityCompatPreContentMaxWait(),
	)
}

// handleAntigravityCompatStreamAfterHeaders starts reading an upstream HTTP 200 SSE
// stream while keeping startTime for TTFT measurement and anchoring the pre-content
// deadline at response-header arrival rather than request start.
func (s *AntigravityGatewayService) handleAntigravityCompatStreamAfterHeaders(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	adapter antigravityCompatStreamAdapter,
	prefix string,
) (*antigravityStreamResult, error) {
	return s.handleAntigravityCompatStreamWithTiming(
		c,
		resp,
		startTime,
		time.Now(),
		originalModel,
		adapter,
		prefix,
		s.antigravityCompatPreContentKeepaliveInterval(),
		s.antigravityCompatPreContentMaxWait(),
	)
}

func (s *AntigravityGatewayService) handleAntigravityCompatStreamWithKeepaliveInterval(
	c *gin.Context, resp *http.Response, startTime time.Time, originalModel string,
	adapter antigravityCompatStreamAdapter, prefix string, interval, maxPreContentWait time.Duration,
) (*antigravityStreamResult, error) {
	return s.handleAntigravityCompatStreamWithTiming(c, resp, startTime, startTime, originalModel, adapter, prefix, interval, maxPreContentWait)
}

func (s *AntigravityGatewayService) handleAntigravityCompatStreamWithTiming(
	c *gin.Context, resp *http.Response, startTime, streamStart time.Time, originalModel string,
	adapter antigravityCompatStreamAdapter, prefix string, interval, maxPreContentWait time.Duration,
) (*antigravityStreamResult, error) {
	w := agStreamWriter(c, prefix)
	processor := antigravity.NewStreamingProcessor(originalModel)
	processor.DeferFinish()
	o := s.pumpOptions(startTime, func(line string) {
		emitAntigravityCompatEvents(c, originalModel, processor.ProcessLine(line), adapter, w)
	})
	o.headers = streamStart
	o.preContentPing = interval
	o.preContentWait = maxPreContentWait
	o.disconnected = w.Disconnected
	o.ping = func() { w.Write([]byte(": ping\n\n")) }
	result, err := s.pumpAntigravity(c, resp, o)
	if err != nil {
		if !c.Writer.Written() {
			return nil, s.mapAntigravityCompatCollectionError(c, err)
		}
		return agStreamFailure(c, result, err, func(reason string) { adapter.WriteError(w, reason) })
	}
	if !result.clientDisconnect {
		if result.usage != nil && (result.usage.InputTokens > 0 || result.usage.OutputTokens > 0 || result.usage.CacheReadInputTokens > 0 || result.usage.ImageOutputTokens > 0) {
			processor.OverrideUsage(antigravity.ClaudeUsage{
				InputTokens:          result.usage.InputTokens,
				OutputTokens:         result.usage.OutputTokens,
				CacheReadInputTokens: result.usage.CacheReadInputTokens,
				ImageOutputTokens:    result.usage.ImageOutputTokens,
			})
		}
		events, _ := processor.Finish()
		emitAntigravityCompatEvents(c, originalModel, events, adapter, w)
		adapter.Finalize(w)
	}
	if result != nil && result.usage != nil {
		UpdateOpsCyberPolicyUsage(c, result.usage.InputTokens+result.usage.CacheCreationInputTokens+result.usage.CacheReadInputTokens, result.usage.OutputTokens)
	}
	return result, nil
}

func (s *AntigravityGatewayService) antigravityCompatStreamTimeout() time.Duration {
	if s.settingService == nil || s.settingService.cfg == nil {
		return 0
	}
	return time.Duration(s.settingService.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
}

func (s *AntigravityGatewayService) antigravityCompatPreContentKeepaliveInterval() time.Duration {
	return antigravityCompatPreContentKeepaliveInterval
}

func (s *AntigravityGatewayService) antigravityCompatPreContentMaxWait() time.Duration {
	if cfg := s.antigravitySSEConfig(); cfg != nil && cfg.Gateway.AntigravityFirstContentTimeout > 0 {
		return time.Duration(cfg.Gateway.AntigravityFirstContentTimeout) * time.Second
	}
	if idle := s.antigravityCompatStreamTimeout(); idle > 2*time.Minute {
		return idle
	}
	return 2 * time.Minute
}

func newAntigravityCompatTimer(timeout time.Duration) (*time.Timer, <-chan time.Time) {
	if timeout <= 0 {
		return nil, nil
	}
	timer := time.NewTimer(timeout)
	return timer, timer.C
}

func resetAntigravityCompatTimer(timer *time.Timer, timeout time.Duration) {
	if timer == nil {
		return
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(timeout)
}

func (s *AntigravityGatewayService) handleChatCompletionsStreamingFromAntigravity(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	includeUsage bool,
) (*antigravityStreamResult, error) {
	return s.handleAntigravityCompatStreamAfterHeaders(
		c,
		resp,
		startTime,
		originalModel,
		newAntigravityChatStreamAdapter(originalModel, includeUsage),
		"antigravity chat completions stream",
	)
}

func (s *AntigravityGatewayService) handleResponsesStreamingFromAntigravity(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
) (*antigravityStreamResult, error) {
	return s.handleAntigravityCompatStreamAfterHeaders(
		c,
		resp,
		startTime,
		originalModel,
		newAntigravityResponsesStreamAdapter(originalModel),
		"antigravity responses stream",
	)
}
