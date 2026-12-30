package studio

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/sse"
	"github.com/mudler/LocalAI/core/services/studio/pages"
)

// The model calls of the page SDK: the page's request is cut down to an
// allow-list and sent to the application's own chat completions route in this
// process, as the user the call runs as, and the route's stream is passed on.

const (
	// maxAIMessages bounds the messages of a model call.
	maxAIMessages = 512
	// aiImageChars is what an image counts as, in characters of text, in the
	// estimate of a call that ends before the model reports its usage.
	aiImageChars = 1000
	// maxSSELine bounds one line of the model's stream.
	maxSSELine = 4 << 20
	// aiModelURL is where the model calls go, in this process: the host never
	// resolves, the transport answers itself.
	aiModelURL = "http://studio.invalid/v1/chat/completions"
)

// aiChatFields are the fields of a chat completion request that a page may
// set. Anything else (model, stream, tools, metadata, the server's own
// extensions) is dropped, so a page cannot pick another model, turn on a tool
// or reach what the grant does not give.
var aiChatFields = map[string]bool{
	"messages": true, "temperature": true, "top_p": true, "top_k": true, "max_tokens": true, "max_completion_tokens": true,
	"stop": true, "seed": true, "presence_penalty": true, "frequency_penalty": true, "response_format": true,
	"reasoning_effort": true,
}

// aiMessageFields are the fields of a message that a page may set.
var aiMessageFields = map[string]bool{"role": true, "content": true, "name": true}

// aiRoles are the roles a message may have. A tool message is dropped: a model
// call is a raw completion with no tools (an agent or a chat call is the way
// to use tools).
var aiRoles = map[string]bool{"system": true, "user": true, "assistant": true}

const aiToolRole = "tool"

// aiChatBody builds the request the route gets from the page's request: the
// allowed fields, the grant's model and a stream with usage. A positive budget
// bounds the answer to what is left of it after an estimate of the prompt. It
// returns the request and the number of characters of its messages, for a call
// that ends before the model reports its usage.
func aiChatBody(raw json.RawMessage, model string, budget int64) ([]byte, int, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil || in == nil {
		return nil, 0, errors.New("request must be a chat completion request object")
	}
	out := map[string]any{}
	for k, v := range in {
		if aiChatFields[k] {
			out[k] = v
		}
	}
	msgs, chars, err := aiMessages(in["messages"])
	if err != nil {
		return nil, 0, err
	}
	out["messages"] = msgs
	out["model"], out["stream"] = model, true
	out["stream_options"] = map[string]any{"include_usage": true}
	if budget > 0 {
		limit := budget - pages.EstimateTokens(chars)
		if limit <= 0 {
			return nil, 0, errBudgetForPrompt
		}
		for _, k := range []string{"max_tokens", "max_completion_tokens"} {
			var n int64
			if v, ok := in[k]; ok && json.Unmarshal(v, &n) == nil && n > 0 && n < limit {
				limit = n
			}
		}
		delete(out, "max_completion_tokens")
		out["max_tokens"] = limit
	}
	body, err := json.Marshal(out)
	return body, chars, err
}

// errBudgetForPrompt means the prompt alone is over what is left of the day.
var errBudgetForPrompt = errors.New("the prompt is longer than what is left of the daily budget")

// aiMessages checks the messages of a model call: known roles, and content
// that is text or a list of text parts and images given as data: URLs. A URL
// the server would fetch is refused, since the call may run as the author.
func aiMessages(raw json.RawMessage) ([]map[string]json.RawMessage, int, error) {
	var list []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return nil, 0, errors.New("request.messages must be a non-empty list of messages")
	}
	if len(list) > maxAIMessages {
		return nil, 0, fmt.Errorf("request.messages has more than %d messages", maxAIMessages)
	}
	chars := 0
	out := make([]map[string]json.RawMessage, 0, len(list))
	for _, m := range list {
		var role string
		_ = json.Unmarshal(m["role"], &role)
		if role == aiToolRole {
			continue
		}
		if !aiRoles[role] {
			return nil, 0, errors.New("a message has no valid role: system, user or assistant")
		}
		kept := map[string]json.RawMessage{}
		for k, v := range m {
			if aiMessageFields[k] {
				kept[k] = v
			}
		}
		n, err := aiContent(m["content"])
		if err != nil {
			return nil, 0, err
		}
		chars += n
		out = append(out, kept)
	}
	if len(out) == 0 {
		return nil, 0, errors.New("request.messages has no message other than tool messages")
	}
	return out, chars, nil
}

func aiContent(raw json.RawMessage) (int, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return utf8.RuneCountInString(text), nil
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return 0, errors.New("a message content is neither text nor a list of parts")
	}
	n := 0
	for _, p := range parts {
		switch p.Type {
		case "text":
			n += utf8.RuneCountInString(p.Text)
		case "image_url":
			if p.ImageURL == nil || !strings.HasPrefix(p.ImageURL.URL, "data:image/") {
				return 0, errors.New("an image must be a data:image/ URL")
			}
			n += aiImageChars
		default:
			return 0, errors.New("a message part must be text or image_url")
		}
	}
	return n, nil
}

// aiModel streams a chat completion of the grant's model as run says. It
// returns the tokens the call used: the model's own count, or, when the stream
// ended before it (an abort), an estimate from the prompt and the streamed
// text. A call that was sent and then aborted is charged at least its prompt.
func (h *Handlers) aiModel(c echo.Context, run aiRun, raw json.RawMessage) (int64, *aiError) {
	body, promptChars, err := aiChatBody(raw, run.grant.ID, run.budget())
	if errors.Is(err, errBudgetForPrompt) {
		return 0, aiErr(http.StatusTooManyRequests, aiBudgetExceeded, err.Error())
	}
	if err != nil {
		return 0, aiErr(http.StatusBadRequest, aiInvalid, err.Error())
	}
	ctx := c.Request().Context()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, aiModelURL, bytes.NewReader(body))
	if err != nil {
		return 0, aiErr(http.StatusInternalServerError, aiUnavailable, "the call could not be made")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.svc.ModelRoundTrip(req, run.user)
	if err != nil {
		if ctx.Err() != nil {
			// Aborted after the request went out: the model may have read
			// the prompt already.
			return pages.EstimateTokens(promptChars), nil
		}
		return 0, aiErr(http.StatusServiceUnavailable, aiUnavailable, "the model cannot be reached now")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, aiModelRefusal(resp)
	}

	w := c.Response()
	sse.SetHeaders(w.Header())
	w.WriteHeader(http.StatusOK)
	w.Flush()

	var (
		usage    int64
		streamed int // characters of the answer so far
		done     bool
	)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), maxSSELine)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			done = true
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				Prompt     int64 `json:"prompt_tokens"`
				Completion int64 `json:"completion_tokens"`
				Total      int64 `json:"total_tokens"`
			} `json:"usage"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			_ = sse.WriteData(w, aiErrorBody(aiErr(0, aiUnavailable, "the model failed during the answer")))
			break
		}
		for _, ch := range chunk.Choices {
			streamed += utf8.RuneCountInString(ch.Delta.Content) + utf8.RuneCountInString(ch.Delta.Reasoning)
		}
		if u := chunk.Usage; u != nil {
			if usage = u.Total; usage == 0 {
				usage = u.Prompt + u.Completion
			}
		}
		_ = sse.WriteRaw(w, data)
	}
	if done {
		_ = sse.WriteRaw(w, "[DONE]")
	} else if ctx.Err() == nil && sc.Err() != nil {
		_ = sse.WriteData(w, aiErrorBody(aiErr(0, aiUnavailable, "the answer was cut off")))
	}
	if usage > 0 {
		return usage, nil
	}
	return pages.EstimateTokens(promptChars) + pages.EstimateTokens(streamed), nil
}

// aiModelRefusal maps the status of a refused chat completion. The route ran
// as the call's user, so a refusal is that user's allowlist or quota.
func aiModelRefusal(resp *http.Response) *aiError {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return aiErr(http.StatusForbidden, aiNoAccess, "the model is not available to the account this call runs as")
	case http.StatusTooManyRequests:
		return aiErr(http.StatusTooManyRequests, aiRateLimited, "the model's quota is spent; try again later")
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return aiErr(http.StatusBadRequest, aiInvalid, "the model refused the request")
	}
	return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the model cannot answer now")
}
