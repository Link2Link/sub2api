package service

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"

	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const antigravityMaxLegs = 32
const antigravityLegRetries = 3

// Keep the exact successful wire request, including the chosen URL, model, project,
// credit settings and any signature repair. A continuation token belongs to this account.
type antigravityLegSource struct {
	io.ReadCloser
	closeOnce sync.Once
	closeErr  error
	next      func(context.Context, string) (*http.Response, error)
}

func (s *antigravityLegSource) Close() error {
	s.closeOnce.Do(func() { s.closeErr = s.ReadCloser.Close() })
	return s.closeErr
}

func doAntigravityInference(upstream HTTPUpstream, req *http.Request, body []byte, proxy string, account *Account) (*http.Response, error) {
	resp, err := upstream.Do(req, proxy, account.ID, account.Concurrency)
	if err != nil || resp == nil || resp.Body == nil || resp.StatusCode != http.StatusOK || !strings.HasSuffix(req.URL.Path, ":streamGenerateContent") {
		return resp, err
	}
	resp.Body = &antigravityLegSource{ReadCloser: resp.Body, next: func(ctx context.Context, token string) (*http.Response, error) {
		payload, err := sjson.DeleteBytes(body, "request.continuation_token")
		if err != nil {
			return nil, err
		}
		payload, err = sjson.SetBytes(payload, "request.continuationToken", token)
		if err != nil {
			return nil, err
		}
		payload, err = sjson.SetBytes(payload, "requestId", "agent-"+uuid.NewString())
		if err != nil {
			return nil, err
		}
		next := req.Clone(ctx)
		wire := payload
		if strings.EqualFold(strings.TrimSpace(next.Header.Get("Content-Encoding")), "gzip") {
			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			if _, err := writer.Write(payload); err != nil {
				_ = writer.Close()
				return nil, err
			}
			if err := writer.Close(); err != nil {
				return nil, err
			}
			wire = compressed.Bytes()
		}
		next.Body = io.NopCloser(bytes.NewReader(wire))
		next.ContentLength = int64(len(wire))
		next.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wire)), nil }
		return upstream.Do(next, proxy, account.ID, account.Concurrency)
	}}
	return resp, nil
}

type antigravityGenerationError struct {
	reason    string
	retryable bool
}

func (e *antigravityGenerationError) Error() string { return e.reason }
func agProtocolError(reason string) error           { return &antigravityGenerationError{reason: reason} }

func agBudgetExhausted(body []byte) bool {
	root := gjson.ParseBytes(body)
	obj := root.Get("error")
	if !obj.IsObject() {
		obj = root.Get("response.error")
	}
	if code := obj.Get("code"); code.Exists() && code.Int() != 3 && code.Int() != 11 && code.Int() != 400 {
		return false
	}
	switch obj.Get("status").String() {
	case "INVALID_ARGUMENT", "OUT_OF_RANGE":
	default:
		return false
	}
	msg := strings.ToLower(obj.Get("message").String())
	return strings.Contains(msg, "max_output_tokens") && strings.Contains(msg, "has already been exhausted") || strings.Contains(msg, "the input token count exceeds the maximum number of tokens allowed") || strings.Contains(msg, "more than the max tokens limit allowed")
}

// A leg reports snapshots (not deltas). Across legs, output/thought tokens add;
// input and cache counters use the latest present value, including explicit zero.
func mergeAntigravityLegUsage(prior, current map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, prior)
	maps.Copy(out, current)
	for _, key := range []string{"candidatesTokenCount", "thoughtsTokenCount"} {
		a, ok := asInt(prior[key])
		b, ok2 := asInt(current[key])
		if ok || ok2 {
			out[key] = a + b
		}
	}
	if details, ok := prior["candidatesTokensDetails"].([]any); ok {
		counts := map[string]int{}
		var modalities []string
		currentDetails, _ := current["candidatesTokensDetails"].([]any)
		for _, list := range [][]any{details, currentDetails} {
			for _, raw := range list {
				item, _ := raw.(map[string]any)
				modality, _ := item["modality"].(string)
				count, _ := asInt(item["tokenCount"])
				if _, ok := counts[modality]; !ok {
					modalities = append(modalities, modality)
				}
				counts[modality] += count
			}
		}
		merged := make([]any, len(modalities))
		for i, m := range modalities {
			merged[i] = map[string]any{"modality": m, "tokenCount": counts[m]}
		}
		out["candidatesTokensDetails"] = merged
	}
	if len(out) > 0 {
		total := 0
		for _, k := range []string{"promptTokenCount", "candidatesTokenCount", "thoughtsTokenCount", "toolUsePromptTokenCount"} {
			n, _ := asInt(out[k])
			total += n
		}
		out["totalTokenCount"] = total
	}
	return out
}

type antigravityLeg struct {
	prior, usage                              map[string]any
	token                                     string
	continuation, terminal, observed, payload bool
	index                                     int
}

// Only the account/route that produced the token can resume it. Do not replay
// an observed leg after a transport failure or synthesize success for an empty leg.
func (s *AntigravityGatewayService) scanAntigravityLegs(ctx context.Context, first io.ReadCloser, emit func(string) bool) error {
	source, _ := first.(*antigravityLegSource)
	seen := map[string]bool{}
	leg := antigravityLeg{index: 1}
	err := s.scanAntigravityLines(first, func(line string) error { return leg.consume(line, emit) })
	for err == nil && leg.continuation {
		if source == nil || strings.TrimSpace(leg.token) == "" || seen[leg.token] {
			return agProtocolError("missing or repeated Antigravity continuation token")
		}
		prior := mergeAntigravityLegUsage(leg.prior, leg.usage)
		if leg.index == antigravityMaxLegs {
			return emitAntigravityLimit(emit, prior)
		}
		_ = source.Close()
		token := leg.token
		seen[token] = true
		leg = antigravityLeg{index: leg.index + 1, prior: prior}
		err = s.readContinuation(ctx, source, token, &leg, emit)
		if errors.Is(err, errAntigravityLegBudget) {
			return emitAntigravityLimit(emit, mergeAntigravityLegUsage(prior, leg.usage))
		}
		if err == nil && !leg.continuation && !leg.terminal && !leg.payload {
			return agProtocolError("empty Antigravity continuation stream")
		}
	}
	return err
}

func (s *AntigravityGatewayService) readContinuation(ctx context.Context, source *antigravityLegSource, token string, leg *antigravityLeg, emit func(string) bool) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempt > 0 {
			timer := time.NewTimer(100 * time.Millisecond << (attempt - 1))
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		retry, err := s.readContinuationAttempt(ctx, source, token, leg, emit)
		if err == nil || !retry || leg.observed || attempt == antigravityLegRetries {
			return err
		}
	}
}
func (s *AntigravityGatewayService) readContinuationAttempt(ctx context.Context, source *antigravityLegSource, token string, leg *antigravityLeg, emit func(string) bool) (bool, error) {
	resp, err := source.next(ctx, token)
	if resp != nil && resp.Body != nil {
		closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
		stop := context.AfterFunc(ctx, closeBody)
		defer func() { stop(); closeBody() }()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return agRetryableRead(err), agProtocolError("Antigravity continuation request failed")
	}
	if resp == nil || resp.Body == nil {
		return false, agProtocolError("empty Antigravity continuation response")
	}
	if resp.StatusCode != http.StatusOK {
		detail := s.readUpstreamErrorBody(resp)
		if resp.StatusCode == 400 && agBudgetExhausted(detail) {
			return false, errAntigravityLegBudget
		}
		return agTransientLegStatus(resp.StatusCode, detail), agProtocolError(fmt.Sprintf("Antigravity continuation returned HTTP %d", resp.StatusCode))
	}
	err = s.scanAntigravityLines(resp.Body, func(line string) error { return leg.consume(line, emit) })
	if err == nil {
		return false, nil
	}
	var gen *antigravityGenerationError
	if errors.As(err, &gen) || errors.Is(err, errAntigravityLegBudget) || errors.Is(err, context.Canceled) {
		return false, err
	}
	return agRetryableRead(err), agProtocolError("Antigravity continuation stream failed")
}
func agRetryableRead(err error) bool {
	return isAntigravityConnectionError(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (leg *antigravityLeg) consume(line string, emit func(string) bool) error {
	data, isData := strings.CutPrefix(line, "data:")
	if !isData {
		if !emit(line) {
			return context.Canceled
		}
		return nil
	}
	data = strings.TrimSpace(data)
	if data == "" || data == "[DONE]" {
		return nil
	}
	if !gjson.Valid(data) {
		return &antigravityGenerationError{reason: "invalid Antigravity SSE payload", retryable: leg.index == 1}
	}
	root := gjson.Parse(data)
	frame := root
	if r := root.Get("response"); r.IsObject() {
		frame = r
	}
	if root.Get("error").IsObject() || frame.Get("error").IsObject() {
		if leg.index > 1 && agBudgetExhausted([]byte(data)) {
			return errAntigravityLegBudget
		}
		return agProtocolError("Antigravity returned an in-stream upstream error")
	}
	leg.observed = true
	cand := frame.Get("candidates.0")
	reason := agField(cand, "finishReason", "finish_reason").String()
	tok := agField(cand, "continuationToken", "continuation_token")
	if tok.Type == gjson.String && tok.Str != "" {
		leg.token = tok.Str
	}
	boundary := strings.EqualFold(reason, "CONTINUATION")
	leg.continuation = leg.continuation || boundary
	leg.terminal = leg.terminal || reason != "" && !boundary
	if leg.terminal && leg.continuation {
		return agProtocolError("conflicting Antigravity continuation and terminal frames")
	}
	if leg.index > 1 && !leg.payload {
		leg.payload, _ = antigravityFrameOutput(frame)
	}
	raw := frame.Raw
	if frame.Index != root.Index {
		for _, key := range []string{"responseId", "modelVersion"} {
			if !frame.Get(key).Exists() {
				if v := root.Get(key); v.Type == gjson.String {
					raw, _ = sjson.Set(raw, key, v.Str)
				}
			}
		}
	}
	if boundary || tok.Exists() {
		for _, key := range []string{"continuationToken", "continuation_token"} {
			raw, _ = sjson.Delete(raw, "candidates.0."+key)
		}
		if boundary {
			raw, _ = sjson.Delete(raw, "candidates.0.finishReason")
			raw, _ = sjson.Delete(raw, "candidates.0.finish_reason")
		}
	}
	if !boundary && reason != "" && cand.Get("finishReason").String() == "" {
		raw, _ = sjson.Set(raw, "candidates.0.finishReason", reason)
	}
	if usage := agField(frame, "usageMetadata", "usage_metadata"); usage.IsObject() {
		if leg.usage == nil {
			leg.usage = map[string]any{}
		}
		snapshot, _ := usage.Value().(map[string]any)
		maps.Copy(leg.usage, snapshot)
		if leg.index == 1 && (len(snapshot) != len(leg.usage) || !frame.Get("usageMetadata").Exists()) {
			raw, _ = sjson.Set(raw, "usageMetadata", leg.usage)
		}
	}
	if leg.index > 1 && (leg.usage != nil || reason != "") {
		raw, _ = sjson.Set(raw, "usageMetadata", mergeAntigravityLegUsage(leg.prior, leg.usage))
	}
	if !emit("data: " + raw) {
		return context.Canceled
	}
	return nil
}

var errAntigravityLegBudget = errors.New("continuation budget exhausted")

func agTransientLegStatus(status int, body []byte) bool {
	if status != 500 && status != 502 && status != 503 && status != 504 {
		return false
	}
	obj := gjson.GetBytes(body, "error")
	if !obj.IsObject() {
		obj = gjson.GetBytes(body, "response.error")
	}
	switch obj.Get("status").String() {
	case "", "INTERNAL", "UNAVAILABLE", "DEADLINE_EXCEEDED":
	default:
		return false
	}
	code := obj.Get("code").Int()
	return code == 0 || code == 13 || code == 14 || code == 4 || code == int64(status)
}
func emitAntigravityLimit(emit func(string) bool, usage map[string]any) error {
	frame := `{"candidates":[{"finishReason":"MAX_TOKENS"}]}`
	if len(usage) > 0 {
		frame, _ = sjson.Set(frame, "usageMetadata", usage)
	}
	if !emit("data: " + frame) {
		return context.Canceled
	}
	return nil
}
func agField(obj gjson.Result, camel, snake string) gjson.Result {
	if v := obj.Get(camel); v.Exists() && v.String() != "" {
		return v
	}
	return obj.Get(snake)
}
func (s *AntigravityGatewayService) scanAntigravityLines(body io.Reader, consume func(string) error) error {
	cfg := s.antigravitySSEConfig()
	limit := defaultMaxLineSize
	if cfg != nil && cfg.Gateway.MaxLineSize > 0 {
		limit = cfg.Gateway.MaxLineSize
	}
	scanner := bufio.NewScanner(body)
	buf := getSSEScannerBuf64K()
	defer putSSEScannerBuf64K(buf)
	scanner.Buffer(buf[:0], limit)
	scanner.Split(newBoundedSSESplit(cfg, limit, nil))
	for scanner.Scan() {
		if err := consume(scanner.Text()); err != nil {
			return err
		}
	}
	return scanner.Err()
}
