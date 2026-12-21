package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// pumpAntigravity reads one logical generation. Only this goroutine touches the
// downstream writer. The scanner owns later leg bodies and the cancellation of
// its context interrupts continuation header waits as well as body reads.
type antigravityPumpOptions struct {
	start, headers                 time.Time
	preContentWait, preContentPing time.Duration
	ping                           func()
	onLine                         func(string)
	disconnected                   func() bool
}

func (s *AntigravityGatewayService) pumpAntigravity(c *gin.Context, resp *http.Response, o antigravityPumpOptions) (*antigravityStreamResult, error) {
	ctx, cancel := context.WithCancel(c.Request.Context())
	scannerDone := make(chan struct{})
	defer func() {
		cancel()
		select {
		case <-scannerDone:
		default:
			// A pending read on the first request predates the pump context.
			_ = resp.Body.Close()
			<-scannerDone
		}
	}()
	result := &antigravityStreamResult{usage: &ClaudeUsage{}}
	events := make(chan antigravityCompatScanEvent, 16)
	budget := newSSEQueueBudget(s.antigravitySSEConfig())
	go func() {
		defer close(scannerDone)
		defer close(events)
		err := s.scanAntigravityLegs(ctx, resp.Body, func(line string) bool {
			if !budget.acquire(len(line), ctx.Done()) {
				return false
			}
			select {
			case events <- antigravityCompatScanEvent{line: line}:
				return true
			case <-ctx.Done():
				budget.release(len(line))
				return false
			}
		})
		if err != nil {
			select {
			case events <- antigravityCompatScanEvent{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	deadline := o.headers.Add(o.preContentWait)
	preTimer := time.NewTimer(time.Until(deadline))
	defer preTimer.Stop()
	preCh := preTimer.C
	idle := s.antigravityCompatStreamTimeout()
	idleTimer, idleCh := newAntigravityCompatTimer(idle)
	if idleTimer != nil {
		defer idleTimer.Stop()
	}
	idleActive := idleCh
	if cfg := s.antigravitySSEConfig(); cfg != nil && cfg.Gateway.AntigravityFirstContentTimeout > 0 {
		idleActive = nil
	}
	var pingTimer *time.Timer
	var pingCh <-chan time.Time
	if o.ping != nil && o.preContentPing > 0 {
		pingTimer = time.NewTimer(time.Until(o.headers.Add(o.preContentPing)))
		defer pingTimer.Stop()
		pingCh = pingTimer.C
	}
	var nextPing time.Duration
	if cfg := s.antigravitySSEConfig(); cfg != nil {
		nextPing = time.Duration(cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}
	setPing := func(interval time.Duration) {
		if pingTimer != nil {
			pingTimer.Stop()
			pingCh = nil
			if interval > 0 {
				pingTimer.Reset(interval)
				pingCh = pingTimer.C
			}
		}
	}
	var counters geminiUsageCounters
	var visible, terminal, started bool
	var shells []string
	shellBytes := 0
	isDisconnected := func() bool { return o.disconnected != nil && o.disconnected() }
	fail := func(err error) (*antigravityStreamResult, error) {
		result.clientDisconnect = isDisconnected() || ctx.Err() != nil
		if result.clientDisconnect {
			return result, nil
		}
		var gen *antigravityGenerationError
		if errors.As(err, &gen) && gen.retryable && !c.Writer.Written() {
			return nil, agEmptyFailover(c, gen.reason)
		}
		return result, err
	}
	flush := func() {
		if started {
			return
		}
		started = true
		preCh = nil
		idleActive = idleCh
		ms := int(time.Since(o.start).Milliseconds())
		result.firstTokenMs = &ms
		for _, line := range shells {
			o.onLine(line)
		}
		shells = nil
		setPing(nextPing)
	}
	timeout := func() (*antigravityStreamResult, error) {
		if !started {
			return fail(&antigravityGenerationError{reason: "pre-content stream timeout", retryable: true})
		}
		return fail(errors.New("stream data interval timeout"))
	}
	for {
		select {
		case <-ctx.Done():
			result.clientDisconnect = true
			return result, nil
		case <-preCh:
			return timeout()
		case <-idleActive:
			return timeout()
		case <-pingCh:
			if !started && !time.Now().Before(deadline) {
				return timeout()
			}
			if !isDisconnected() {
				o.ping()
			}
			if started {
				setPing(nextPing)
			} else {
				setPing(o.preContentPing)
			}
		case ev, open := <-events:
			if open {
				budget.release(len(ev.line))
			}
			if !started && !time.Now().Before(deadline) {
				return timeout()
			}
			if !open {
				if !visible && !terminal {
					return fail(&antigravityGenerationError{reason: "empty_stream", retryable: true})
				}
				result.clientDisconnect = isDisconnected()
				return result, nil
			}
			if ev.err != nil {
				if !started && !c.Writer.Written() && !errors.Is(ev.err, bufio.ErrTooLong) {
					var gen *antigravityGenerationError
					if !errors.As(ev.err, &gen) {
						return nil, agEmptyFailover(c, "stream_read_error")
					}
				}
				return fail(ev.err)
			}
			resetAntigravityCompatTimer(idleTimer, idle)
			payload, data := strings.CutPrefix(ev.line, "data:")
			if !data {
				if started {
					o.onLine(ev.line)
				}
				continue
			}
			frame := gjson.Parse(strings.TrimSpace(payload))
			s.observeAntigravityGeminiSSELine(c, ev.line)
			if u := counters.observe([]byte(frame.Raw)); u != nil {
				result.usage = u
			}
			reason := frame.Get("candidates.0.finishReason").String()
			hasOutput, thought := antigravityFrameOutput(frame)
			visible = visible || hasOutput
			switch reason {
			case "STOP":
				if !visible && frame.Get("promptFeedback.blockReason").String() == "" {
					return fail(&antigravityGenerationError{reason: "empty_stream", retryable: true})
				}
			case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "MALFORMED_RESPONSE":
				return fail(&antigravityGenerationError{reason: reason, retryable: !visible})
			}
			terminal = terminal || reason != "" || frame.Get("promptFeedback.blockReason").String() != ""
			if !started && !visible && !thought && !terminal {
				// Even without a first token, signatures and usage must not buffer without bound.
				if len(shells) >= 128 || shellBytes+len(ev.line) > 256<<10 {
					return fail(agProtocolError("Antigravity pre-content buffer exceeded"))
				}
				shells = append(shells, ev.line)
				shellBytes += len(ev.line)
				continue
			}
			flush()
			o.onLine(ev.line)
			setPing(nextPing)
		}
	}
}

func antigravityFrameOutput(frame gjson.Result) (visible, thought bool) {
	frame.Get("candidates").ForEach(func(_, c gjson.Result) bool {
		visible = visible || len(c.Get("groundingMetadata.groundingChunks").Array()) > 0 || len(c.Get("groundingMetadata.webSearchQueries").Array()) > 0
		c.Get("content.parts").ForEach(func(_, p gjson.Result) bool {
			if p.Get("text").String() != "" {
				if p.Get("thought").Bool() {
					thought = true
				} else {
					visible = true
				}
			}
			// Preserve other payload types (including media and future Gemini parts).
			p.ForEach(func(k, v gjson.Result) bool {
				switch k.String() {
				case "text", "thought", "thoughtSignature", "thought_signature":
				case "functionCall", "function_call":
					visible = visible || strings.TrimSpace(v.Get("name").String()) != ""
				default:
					visible = true
				}
				return true
			})
			return true
		})
		return true
	})
	return
}
func agEmptyFailover(c *gin.Context, reason string) error {
	setOpsUpstreamError(c, http.StatusBadGateway, reason, "")
	body, _ := json.Marshal(map[string]string{"error": reason})
	return &UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: body, RetryableOnSameAccount: true, SameAccountRetryMax: 1, RequestScopedTransient: true}
}
func agStreamErrorReason(err error) string {
	var gen *antigravityGenerationError
	if errors.As(err, &gen) {
		if gen.reason == "pre-content stream timeout" {
			return "stream_timeout"
		}
		return gen.reason
	}
	if errors.Is(err, bufio.ErrTooLong) {
		return "response_too_large"
	}
	if err.Error() == "stream data interval timeout" {
		return "stream_timeout"
	}
	return "stream_read_error"
}
func agStreamFailure(c *gin.Context, result *antigravityStreamResult, err error, writeError func(string)) (*antigravityStreamResult, error) {
	var failover *UpstreamFailoverError
	if errors.As(err, &failover) {
		return nil, err
	}
	reason := agStreamErrorReason(err)
	writeError(reason)
	MarkResponseCommitted(c)
	setOpsUpstreamError(c, http.StatusBadGateway, reason, "")
	var gen *antigravityGenerationError
	if result != nil && result.firstTokenMs == nil && errors.As(err, &gen) && gen.retryable {
		return result, newAntigravityCompatCommittedNoContentError(err.Error())
	}
	return nil, err
}
func (s *AntigravityGatewayService) pumpOptions(start time.Time, onLine func(string)) antigravityPumpOptions {
	return antigravityPumpOptions{start: start, headers: time.Now(), preContentWait: s.antigravityCompatPreContentMaxWait(), preContentPing: s.antigravityCompatPreContentKeepaliveInterval(), onLine: onLine}
}
func agStreamWriter(c *gin.Context, prefix string) *antigravityClientWriter {
	writer := newAntigravityClientWriter(c.Writer, c.Writer, prefix)
	writer.beforeFirstWrite = func() {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)
	}
	return writer
}

// Aggregate the same guarded generation for all non-streaming consumers. Keep
// terminal metadata even when the last event is usage-only or has no parts.
func (s *AntigravityGatewayService) collectAntigravity(c *gin.Context, resp *http.Response, start time.Time) ([]byte, *antigravityStreamResult, error) {
	var final map[string]any
	var parts []map[string]any
	var usage any
	var finish string
	o := s.pumpOptions(start, func(line string) {
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			return
		}
		var frame map[string]any
		if json.Unmarshal([]byte(payload), &frame) != nil {
			return
		}
		if u, ok := frame["usageMetadata"]; ok {
			usage = u
		}
		if r := extractGeminiFinishReason(frame); r != "" {
			finish = r
		}
		if final == nil || frame["candidates"] != nil || frame["promptFeedback"] != nil {
			final = frame
		}
		parts = append(parts, extractGeminiParts(frame)...)
	})
	result, err := s.pumpAntigravity(c, resp, o)
	if err != nil {
		return nil, nil, err
	}
	if result.clientDisconnect {
		return nil, nil, context.Canceled
	}
	if final == nil {
		return nil, nil, agEmptyFailover(c, "empty_stream")
	}
	final = mergeCollectedPartsToResponse(final, parts)
	if usage != nil {
		final["usageMetadata"] = usage
	}
	if cs, ok := final["candidates"].([]any); ok && len(cs) > 0 && finish != "" {
		if c, ok := cs[0].(map[string]any); ok {
			c["finishReason"] = finish
		}
	}
	raw, err := json.Marshal(final)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal Antigravity response: %w", err)
	}
	return raw, result, nil
}
