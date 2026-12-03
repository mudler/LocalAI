package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/cogito"
	"github.com/mudler/cogito/clients"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/priority"
	"github.com/mudler/LocalAI/core/privacy"
)

// maxRewriteBody caps a request body that LLMWith reads to add its fields. A
// request with attached images can be large; nothing legitimate is bigger.
const maxRewriteBody = 512 << 20

// usageTail is how much of a response is kept to find its usage object. The
// object comes last, in the final chunk of a stream or at the end of the
// JSON body.
const usageTail = 16 << 10

// nodeHeader is middleware.NodeHeaderName. The middleware package is not
// imported here: the provider sits below the HTTP layer.
const nodeHeader = "X-LocalAI-Node"

// Params are the sampling fields and the usage hook of one chat's model
// client. A nil pointer or an empty string leaves the model's own default.
type Params struct {
	// Privacy is the incognito level of the chat. Every request of the client
	// carries it in its context, so the chat route keeps what the level
	// allows (no trace, counters only, for zero-retention).
	Privacy privacy.Level
	// Priority is the class the backend serves the chat's requests with
	// (core/priority): Interactive when a person waits, Batch for work that
	// runs on its own. It rides in the request context, which the chat route
	// trusts only from the internal user, so it needs a user.
	Priority        priority.Class
	Temperature     *float64
	TopP            *float64
	TopK            *int
	ReasoningEffort string
	// OnUsage, when set, is called once for each model request that reports
	// token counts. It asks the route for stream usage and timings.
	OnUsage func(Usage)
	// StartInference opens a call, including any internal loading retries.
	StartInference func() InferenceCall
	// OnLoading, when set, is called each time a request finds the model
	// still loading, before the client waits and asks again.
	OnLoading func(Loading)
	// TakeVideos, when set, is asked for each chat request. The data: URIs it
	// returns are added to the last user message as video_url parts. The agent
	// harness drops audio and video parts, so videos go in here, once, with
	// the request that follows the user's message.
	TakeVideos func() []string
	// OnlyLastImages sends the images of the last user message only. The
	// harness keeps the images of a message in the history, so without it
	// every later request of the chat would carry every image again, and a
	// few photos would fill the context. The images of an earlier message
	// become OlderImageNote; the model can look at the file again with
	// describe_image. The last user message keeps its images for every
	// request of its turn, tool calls included.
	OnlyLastImages bool
	// PreserveThinking asks the model's chat template to keep the reasoning
	// of earlier turns (chat_template_kwargs.preserve_thinking). A template
	// that keeps the reasoning of the last turn only renders every earlier
	// answer again without it when a new turn starts: the prompt then changes
	// from the first answer of the turn before, and the server evaluates
	// everything after it again instead of reusing its cache. A template that
	// does not know the argument ignores it.
	PreserveThinking bool
	// NoServerTools makes every request of the client a plain model call
	// (auth.WithoutServerTools): the route runs no tool on the server, no MCP
	// server also with mcp.auto, no assistant and no add-on tool. The chats
	// of add-on runs set it, so only the tools the person allowed can run.
	NoServerTools bool
}

// OlderImageNote takes the place of the images of an earlier user message.
const OlderImageNote = "[An image was attached here. It is not sent again: to look at it again, use describe_image on its file.]"

// Usage is what one model request used.
type Usage struct {
	// PromptTokens is the size of the context the request sent: the number the
	// context meter shows.
	PromptTokens     int
	CompletionTokens int
	// TokensPerSecond is the generation speed, or 0 when the backend gave no timing.
	TokensPerSecond float64
	// PromptMillis is the time the backend took to read the prompt, or 0 when
	// it gave no timing.
	PromptMillis float64
	// Node is the worker that served the request in distributed mode. It is
	// set only when the server exposes the node header, which an
	// administrator turns on.
	Node string
}

// LLMWith is LLM with the chat's own settings added to every request.
func (p *Provider) LLMWith(user *auth.User, model string, params Params) cogito.LLM {
	llm := clients.NewLocalAILLM(model, "", baseURL)
	client := p.transport.ClientOnLoading(user, params.OnLoading)
	if params.isZero() {
		llm.SetHTTPClient(client)
		return llm
	}
	client.Transport = &paramsTransport{next: client.Transport, params: params}
	llm.SetHTTPClient(client)
	if params.StartInference != nil {
		return &inferenceClient{LocalAIClient: llm, start: params.StartInference}
	}
	return llm
}

func (p Params) isZero() bool {
	return p.Privacy == privacy.Normal && p.Priority == priority.Default && p.Temperature == nil && p.TopP == nil && p.TopK == nil && p.ReasoningEffort == "" && p.OnUsage == nil && p.StartInference == nil && p.TakeVideos == nil && !p.OnlyLastImages && !p.PreserveThinking && !p.NoServerTools
}

type paramsTransport struct {
	next   http.RoundTripper
	params Params
}

func (t *paramsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.params.NoServerTools {
		req = req.WithContext(auth.WithoutServerTools(req.Context()))
	}
	if t.params.Privacy.Incognito() {
		req = req.WithContext(privacy.WithLevel(req.Context(), t.params.Privacy))
	}
	if t.params.Priority != priority.Default {
		req = req.WithContext(priority.WithClass(req.Context(), t.params.Priority))
	}
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/chat/completions") || req.Body == nil {
		return t.next.RoundTrip(req)
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, maxRewriteBody+1))
	_ = req.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("studio provider: read the request: %w", err)
	}
	if len(raw) > maxRewriteBody {
		return nil, fmt.Errorf("studio provider: the request is larger than %d bytes", maxRewriteBody)
	}
	body, err := t.rewrite(raw)
	if err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	if t.params.OnUsage != nil {
		// Without this header the route leaves the timings out of the usage.
		req.Header.Set("Extra-Usage", "1")
	}
	start := time.Now()
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode/100 != 2 {
		return resp, err
	}
	node := resp.Header.Get(nodeHeader)
	if routed, ok := req.Context().Value(routeKey{}).(func(string)); ok && node != "" && req.Context().Err() == nil {
		routed(node)
	}
	if t.params.OnUsage == nil {
		return resp, nil
	}
	report := t.params.OnUsage
	resp.Body = &usageBody{rc: resp.Body, start: start, report: func(u Usage) {
		u.Node = node
		report(u)
	}}
	return resp, nil
}

// rewrite adds the chat's settings to a chat request. Fields the chat sets win
// over what the loop wrote, because the person chose them.
func (t *paramsTransport) rewrite(raw []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("studio provider: the request is not JSON: %w", err)
	}
	set := func(key string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		m[key] = b
		return nil
	}
	var err error
	if t.params.Temperature != nil {
		err = set("temperature", *t.params.Temperature)
	}
	if err == nil && t.params.TopP != nil {
		err = set("top_p", *t.params.TopP)
	}
	if err == nil && t.params.TopK != nil {
		err = set("top_k", *t.params.TopK)
	}
	if err == nil && t.params.ReasoningEffort != "" {
		err = set("reasoning_effort", t.params.ReasoningEffort)
	}
	if err == nil && t.params.PreserveThinking {
		err = setTemplateKwarg(m, "preserve_thinking", true)
	}
	if err == nil && t.params.OnUsage != nil && string(m["stream"]) == "true" {
		err = set("stream_options", map[string]bool{"include_usage": true})
	}
	if err == nil && t.params.OnlyLastImages {
		err = dropOlderImages(m)
	}
	if err == nil && t.params.TakeVideos != nil {
		err = addVideos(m, t.params.TakeVideos())
	}
	if err != nil {
		return nil, fmt.Errorf("studio provider: set the chat settings: %w", err)
	}
	return json.Marshal(m)
}

// setTemplateKwarg sets one chat_template_kwargs key of the request and keeps
// the others.
func setTemplateKwarg(m map[string]json.RawMessage, key string, v any) error {
	kw := map[string]any{}
	if raw, ok := m["chat_template_kwargs"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &kw); err != nil {
			return err
		}
	}
	kw[key] = v
	b, err := json.Marshal(kw)
	if err != nil {
		return err
	}
	m["chat_template_kwargs"] = b
	return nil
}

// addVideos appends video_url parts to the last user message of the request.
func addVideos(m map[string]json.RawMessage, uris []string) error {
	if len(uris) == 0 {
		return nil
	}
	var msgs []json.RawMessage
	if err := json.Unmarshal(m["messages"], &msgs); err != nil {
		return err
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(msgs[i], &msg); err != nil {
			return err
		}
		if string(msg["role"]) != `"user"` {
			continue
		}
		var parts []any
		var text string
		switch err := json.Unmarshal(msg["content"], &text); {
		case err == nil:
			parts = append(parts, map[string]string{"type": "text", "text": text})
		default:
			if err := json.Unmarshal(msg["content"], &parts); err != nil {
				return err
			}
		}
		for _, u := range uris {
			parts = append(parts, map[string]any{"type": "video_url", "video_url": map[string]string{"url": u}})
		}
		content, err := json.Marshal(parts)
		if err != nil {
			return err
		}
		msg["content"] = content
		if msgs[i], err = json.Marshal(msg); err != nil {
			return err
		}
		raw, err := json.Marshal(msgs)
		if err != nil {
			return err
		}
		m["messages"] = raw
		return nil
	}
	return nil
}

// dropOlderImages replaces the image parts of every user message but the last
// with one OlderImageNote per message.
func dropOlderImages(m map[string]json.RawMessage) error {
	if len(m["messages"]) == 0 {
		return nil
	}
	var msgs []map[string]json.RawMessage
	if err := json.Unmarshal(m["messages"], &msgs); err != nil {
		return err
	}
	last := -1
	for i, msg := range slices.Backward(msgs) {
		if string(msg["role"]) == `"user"` {
			last = i
			break
		}
	}
	changed := false
	for i := 0; i < last; i++ {
		if string(msgs[i]["role"]) != `"user"` {
			continue
		}
		var parts []map[string]any
		if json.Unmarshal(msgs[i]["content"], &parts) != nil {
			continue // a string content has no images
		}
		kept := make([]map[string]any, 0, len(parts))
		noted := false
		for _, p := range parts {
			if p["type"] != "image_url" {
				kept = append(kept, p)
				continue
			}
			if !noted {
				kept = append(kept, map[string]any{"type": "text", "text": OlderImageNote})
				noted = true
			}
		}
		if !noted {
			continue
		}
		content, err := json.Marshal(kept)
		if err != nil {
			return err
		}
		msgs[i]["content"] = content
		changed = true
	}
	if !changed {
		return nil
	}
	raw, err := json.Marshal(msgs)
	if err != nil {
		return err
	}
	m["messages"] = raw
	return nil
}

// usageBody passes a response through and reports the usage it carries when
// the body ends.
type usageBody struct {
	rc     io.ReadCloser
	start  time.Time
	report func(Usage)

	mu   sync.Mutex
	tail []byte
	done bool
}

func (b *usageBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.mu.Lock()
		b.tail = append(b.tail, p[:n]...)
		if len(b.tail) > usageTail {
			b.tail = append(b.tail[:0], b.tail[len(b.tail)-usageTail:]...)
		}
		b.mu.Unlock()
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *usageBody) Close() error {
	b.finish()
	return b.rc.Close()
}

func (b *usageBody) finish() {
	b.mu.Lock()
	if b.done {
		b.mu.Unlock()
		return
	}
	b.done = true
	tail := b.tail
	b.mu.Unlock()
	if u, ok := parseUsage(tail, time.Since(b.start)); ok {
		b.report(u)
	}
}

// parseUsage finds the last "usage" object in the tail of a response.
func parseUsage(tail []byte, elapsed time.Duration) (Usage, bool) {
	i := bytes.LastIndex(tail, []byte(`"usage":`))
	if i < 0 {
		return Usage{}, false
	}
	var u struct {
		Prompt     int     `json:"prompt_tokens"`
		Completion int     `json:"completion_tokens"`
		GenMillis  float64 `json:"timing_token_generation"`
		PromptMs   float64 `json:"timing_prompt_processing"`
	}
	dec := json.NewDecoder(bytes.NewReader(tail[i+len(`"usage":`):]))
	if err := dec.Decode(&u); err != nil || (u.Prompt == 0 && u.Completion == 0) {
		return Usage{}, false
	}
	out := Usage{PromptTokens: u.Prompt, CompletionTokens: u.Completion, PromptMillis: u.PromptMs}
	switch {
	case u.GenMillis > 0:
		out.TokensPerSecond = float64(u.Completion) / (u.GenMillis / 1000)
	case elapsed > 0 && u.Completion > 0:
		// The backend gave no timing: the whole request time is a lower bound on speed.
		out.TokensPerSecond = float64(u.Completion) / elapsed.Seconds()
	}
	return out, true
}
