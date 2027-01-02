package middleware

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/routing/billing"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	"github.com/mudler/xlog"
)

// usageResponseBody is the minimal structure we need from an OpenAI-shaped
// JSON response. Anthropic responses are decoded separately because their
// usage block uses different field names (input_tokens / output_tokens).
type usageResponseBody struct {
	Model string `json:"model"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
}

// anthropicResponseBody covers /v1/messages JSON responses.
type anthropicResponseBody struct {
	Model string `json:"model"`
	Usage *struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
}

// UsageMiddleware records token usage for inference requests via the
// billing.Recorder. Two paths produce a record:
//
//  1. Handler-stamped (preferred): the request handler called
//     middleware.StampUsage with the canonical token counts before
//     returning. This is the only reliable path for streaming responses
//     — clients rarely set OpenAI's stream_options.include_usage, and
//     Anthropic's usage lives in a separate message_delta event.
//  2. Body-parsed (fallback): the response is parsed for an OpenAI- or
//     Anthropic-shaped usage block. Used by passthrough proxies and
//     foreign endpoints.
//
// Recorder being nil (e.g., --disable-stats) makes the middleware a
// transparent pass-through. fallbackUser is used when auth.GetUser(c)
// returns nil; without it, an unauthenticated request would be dropped.
//
// Every request that fails to produce a record ticks
// localai_usage_unrecorded_total so silent billing misses are observable.
func UsageMiddleware(recorder *billing.Recorder, fallbackUser *auth.User) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if recorder == nil {
				return next(c)
			}

			startTime := time.Now()

			// Wrap response writer to capture body for the fallback parser.
			// When the handler stamps the context we never read it. A stream
			// keeps only its last data line, which is all the parser reads.
			origWriter := c.Response().Writer
			mw := &usageBodyWriter{ResponseWriter: origWriter}
			c.Response().Writer = mw

			handlerErr := next(c)

			c.Response().Writer = origWriter

			endpoint := c.Request().URL.Path

			if c.Response().Status < 200 || c.Response().Status >= 300 {
				return handlerErr
			}

			user := auth.GetUser(c)
			if user == nil {
				user = fallbackUser
			}
			if user == nil || user.ID == "" {
				billing.CountUnrecorded(context.Background(), endpoint, "no_user")
				return handlerErr
			}

			model, prompt, completion, total, ok := tokensFromContext(c)
			if !ok {
				model, prompt, completion, total, ok = mw.tokens(c.Response().Header().Get("Content-Type"))
			}
			if !ok {
				billing.CountUnrecorded(context.Background(), endpoint, "no_usage")
				return handlerErr
			}

			requested, served := modelsFromContext(c, model)
			pre, post := promptTokensFromContext(c, prompt)

			source := auth.GetSource(c)
			if source == "" {
				// Auth disabled or unrecognised path: classify as web so the row is still
				// bucketable rather than silently dropped from per-source aggregates.
				source = auth.UsageSourceWeb
			}

			record := &auth.UsageRecord{
				UserID:                 user.ID,
				UserName:               user.Name,
				Source:                 source,
				Model:                  model,
				Endpoint:               endpoint,
				PromptTokens:           prompt,
				CompletionTokens:       completion,
				TotalTokens:            total,
				Duration:               time.Since(startTime).Milliseconds(),
				CreatedAt:              startTime,
				RequestedModel:         requested,
				ServedModel:            served,
				Backend:                backendFromContext(c),
				PreFilterPromptTokens:  pre,
				PostFilterPromptTokens: post,
				CorrelationID:          correlationIDFromContext(c),
			}

			// A zero-retention request keeps the counters only, so quotas and
			// usage reports go on working; the metadata the backend returned
			// stays out.
			if privacy.Allows(c.Request().Context(), privacy.StoreContent) {
				if data, ok := c.Get(responseMetadataKey).(string); ok {
					record.Metadata = data
				}
			} else {
				record.Incognito = true
			}

			if key := auth.GetAPIKey(c); key != nil {
				id := key.ID
				record.APIKeyID = &id
				record.APIKeyName = key.Name
			}

			if err := recorder.Record(context.Background(), record); err != nil {
				xlog.Error("usage middleware: recorder.Record failed", "error", err, "user", user.ID, "model", model)
				billing.CountUnrecorded(context.Background(), endpoint, "record_failed")
			}

			return handlerErr
		}
	}
}

// tokensFromContext returns canonical token counts stamped by a handler
// via middleware.StampUsage. Returns ok=false when no stamp is present
// — the caller then tries the body-parse fallback.
//
// A model name without token counts is not considered "stamped" because a
// record with zero tokens looks the same as a never-recorded request to
// later analytics; the second condition is what gates ok.
func tokensFromContext(c echo.Context) (model string, prompt, completion, total int64, ok bool) {
	if v, found := c.Get(ContextKeyResponseModel).(string); found {
		model = v
	}
	pPresent := false
	cPresent := false
	if v, found := c.Get(ContextKeyPromptTokens).(int64); found {
		prompt = v
		pPresent = true
	}
	if v, found := c.Get(ContextKeyCompletionTokens).(int64); found {
		completion = v
		cPresent = true
	}
	if v, found := c.Get(ContextKeyTotalTokens).(int64); found {
		total = v
	} else {
		total = prompt + completion
	}
	ok = pPresent || cPresent
	return
}

// tokensFromBody covers the passthrough-proxy / foreign-endpoint case
// where no handler stamps the context. Returns ok=false on any parse
// failure or missing-usage; the caller increments the unrecorded counter.
func tokensFromBody(responseBytes []byte, contentType string) (model string, prompt, completion, total int64, ok bool) {
	if len(responseBytes) == 0 {
		return
	}
	isJSON := contentType == "" || contentType == "application/json" || bytes.HasPrefix([]byte(contentType), []byte("application/json"))
	isSSE := bytes.HasPrefix([]byte(contentType), []byte("text/event-stream"))
	if !isJSON && !isSSE {
		return
	}

	payload := responseBytes
	if isSSE {
		// For SSE, the canonical usage chunk is the *last* non-[DONE] data
		// line. OpenAI clients only emit one if stream_options.include_usage
		// is set; Anthropic emits a final message_delta with usage. Both
		// fit the "last data: line" rule.
		last, lastOk := lastSSEData(responseBytes)
		if !lastOk {
			return
		}
		payload = last
	}
	return tokensFromPayload(payload)
}

// tokensFromPayload reads the usage block of one OpenAI- or Anthropic-shaped
// JSON document.
func tokensFromPayload(payload []byte) (model string, prompt, completion, total int64, ok bool) {
	// Try OpenAI shape first (handles /v1/chat/completions, /v1/completions,
	// /v1/embeddings, /v1/edits, and any proxy that translates to OpenAI).
	// A usage block whose token fields all decoded to zero is ambiguous —
	// it could be an Anthropic body that happens to have a `usage` key —
	// so fall through to the Anthropic parser instead of recording zeros.
	var openAI usageResponseBody
	if err := json.Unmarshal(payload, &openAI); err == nil && openAI.Usage != nil {
		if openAI.Usage.PromptTokens != 0 || openAI.Usage.CompletionTokens != 0 || openAI.Usage.TotalTokens != 0 {
			model = openAI.Model
			prompt = openAI.Usage.PromptTokens
			completion = openAI.Usage.CompletionTokens
			total = openAI.Usage.TotalTokens
			if total == 0 {
				total = prompt + completion
			}
			ok = true
			return
		}
	}

	// Fall through to Anthropic shape (proxy passthrough territory).
	var ant anthropicResponseBody
	if err := json.Unmarshal(payload, &ant); err == nil && ant.Usage != nil {
		if ant.Usage.InputTokens != 0 || ant.Usage.OutputTokens != 0 {
			model = ant.Model
			prompt = ant.Usage.InputTokens
			completion = ant.Usage.OutputTokens
			total = prompt + completion
			ok = true
			return
		}
	}

	return
}

// modelsFromContext returns (requested, served) using context-set values
// when present, falling back to the response-reported model for both.
// The router middleware (subsystem 2 of the routing plan) populates
// these; until it lands they are equal.
func modelsFromContext(c echo.Context, fallback string) (string, string) {
	requested := fallback
	served := fallback
	if v, ok := c.Get(ContextKeyRequestedModel).(string); ok && v != "" {
		requested = v
	}
	if v, ok := c.Get(ContextKeyServedModel).(string); ok && v != "" {
		served = v
	}
	return requested, served
}

// backendFromContext resolves the immutable serving backend identifier at
// request completion (after routing and any failover retries have finalized):
//  1. Explicit ContextKeyServedBackend if stamped on echo.Context.
//  2. Winning distributed worker node ID from an existing distributedhdr holder
//     ("node:<id>"), without mutating context or exposing HTTP headers.
//  3. Active ModelConfig on echo.Context: remote connection ID ("remote:<id>")
//     when proxying to a remote backend, otherwise the configured backend name.
//
// Returns "" when no serving backend identity is available; grouped queries
// normalize empty values to auth.UsageBackendUnknown ("unknown").
func backendFromContext(c echo.Context) string {
	if v, ok := c.Get(ContextKeyServedBackend).(string); ok && v != "" {
		return v
	}
	if req := c.Request(); req != nil {
		if nodeID := distributedhdr.Load(distributedhdr.Holder(req.Context())); nodeID != "" {
			return "node:" + nodeID
		}
	}
	if cfg, ok := c.Get(CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig); ok && cfg != nil {
		if cfg.Proxy.Remote != "" {
			return "remote:" + cfg.Proxy.Remote
		}
		if cfg.Backend != "" {
			return cfg.Backend
		}
	}
	return ""
}

func promptTokensFromContext(c echo.Context, fallback int64) (int64, int64) {
	pre := fallback
	post := fallback
	if v, ok := c.Get(ContextKeyPreFilterPromptTokens).(int64); ok && v > 0 {
		pre = v
	}
	if v, ok := c.Get(ContextKeyPostFilterPromptTokens).(int64); ok && v > 0 {
		post = v
	}
	return pre, post
}

func correlationIDFromContext(c echo.Context) string {
	if v, ok := c.Get(ContextKeyCorrelationID).(string); ok {
		return v
	}
	// X-Correlation-ID header is set by trace.go middleware; read it as a
	// fallback if the echo-context binding hasn't been populated yet.
	return c.Response().Header().Get("X-Correlation-ID")
}

// lastSSEData returns the payload of the last "data: " line whose content is not "[DONE]".
func lastSSEData(b []byte) ([]byte, bool) {
	prefix := []byte("data: ")
	var last []byte
	for _, line := range bytes.Split(b, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		if bytes.HasPrefix(line, prefix) {
			payload := line[len(prefix):]
			if !bytes.Equal(payload, []byte("[DONE]")) {
				last = payload
			}
		}
	}
	return last, last != nil
}

// usageBodyWriter keeps what tokensFromBody needs of a response: the whole
// body of a JSON response, and only the last data line of an event stream. A
// stream sends a chunk per token, and keeping all of it cost a copy of the
// whole stream for every request.
type usageBodyWriter struct {
	http.ResponseWriter

	started bool
	sse     bool
	body    bytes.Buffer // a non-stream body, or the open line of a stream
	last    []byte       // payload of the last data line of a stream
	hasLast bool
}

func (w *usageBodyWriter) Write(b []byte) (int, error) {
	if !w.started {
		w.started = true
		w.sse = isEventStream(w.Header().Get("Content-Type"))
	}
	if !w.sse {
		w.body.Write(b)
		return w.ResponseWriter.Write(b)
	}
	rest := b
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			w.body.Write(rest)
			break
		}
		if w.body.Len() == 0 {
			w.sseLine(rest[:i])
		} else {
			w.body.Write(rest[:i])
			w.sseLine(w.body.Bytes())
			w.body.Reset()
		}
		rest = rest[i+1:]
	}
	return w.ResponseWriter.Write(b)
}

// sseLine applies the line rule of lastSSEData to one line.
func (w *usageBodyWriter) sseLine(line []byte) {
	line = bytes.TrimRight(line, "\r")
	payload, found := bytes.CutPrefix(line, sseDataPrefix)
	if !found || bytes.Equal(payload, sseDone) {
		return
	}
	w.last = append(w.last[:0], payload...)
	w.hasLast = true
}

// tokens returns the usage of the response, as tokensFromBody does for the
// whole body. A stream is judged by the content type it was sent with.
func (w *usageBodyWriter) tokens(contentType string) (model string, prompt, completion, total int64, ok bool) {
	if !w.started || !w.sse {
		return tokensFromBody(w.body.Bytes(), contentType)
	}
	if w.body.Len() > 0 {
		// The text after the last newline is a line too.
		w.sseLine(w.body.Bytes())
		w.body.Reset()
	}
	if !w.hasLast {
		return
	}
	return tokensFromPayload(w.last)
}

func (w *usageBodyWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Hijack lets WebSocket upgraders reach the underlying connection.
func (w *usageBodyWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

var (
	sseDataPrefix = []byte("data: ")
	sseDone       = []byte("[DONE]")
)

func isEventStream(contentType string) bool {
	return strings.HasPrefix(contentType, "text/event-stream")
}
