package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
)

// OpenAI Chat Completions wire-format types. Narrowed to the fields
// translate mode needs to preserve through the Reply proto: content,
// role, tool_calls (typed so we can map them to pb.ToolCallDelta),
// and sampling params copied verbatim from PredictOptions.
//
// Provider-specific extensions (logit_bias, function calling beyond
// tool_calls, etc.) are not modelled — passthrough mode covers callers
// that need full upstream fidelity.

type openAIRequest struct {
	Model            string          `json:"model"`
	Messages         []openAIMessage `json:"messages"`
	Stream           bool            `json:"stream,omitempty"`
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"top_p,omitempty"`
	MaxTokens        *int32          `json:"max_completion_tokens,omitempty"` // newer OpenAI models reject max_tokens ("use max_completion_tokens instead")
	Stop             []string        `json:"stop,omitempty"`
	FrequencyPenalty *float64        `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64        `json:"presence_penalty,omitempty"`
	Tools            json.RawMessage `json:"tools,omitempty"`
	ToolChoice       json.RawMessage `json:"tool_choice,omitempty"`
	// StreamOptions asks for the usage frame. OpenAI sends no usage on a
	// stream unless include_usage is set.
	StreamOptions *openAIStreamOptions `json:"stream_options,omitempty"`
}

type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	Name       string           `json:"name,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

// openAIToolCall covers both the non-streaming response shape (full
// id+function+arguments) and the streaming-delta shape (sparse fields,
// index assignment). The proto's ToolCallDelta absorbs both — name is
// set on first appearance, arguments arrive incrementally in streaming.
type openAIToolCall struct {
	Index    int                `json:"index,omitempty"`
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function openAIFunctionCall `json:"function,omitempty"`
}

type openAIFunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// openAIContent is the content of a response message or a streaming
// delta. OpenAI sends a string, but some OpenAI-compatible APIs also send
// an array of typed parts: Mistral's reasoning models return
// [{"type":"thinking","thinking":[{"type":"text","text":"..."}]},
// {"type":"text","text":"..."}], and their stream switches between the
// array and the string within one response. Decoding into a plain string
// fails the whole request, so both shapes are accepted: text parts become
// the answer, thinking parts the reasoning. Other part types carry nothing
// a Reply can hold and are ignored.
type openAIContent struct {
	Text      string
	Reasoning string
}

type openAIContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking json.RawMessage `json:"thinking"`
}

func (c *openAIContent) UnmarshalJSON(data []byte) error {
	*c = openAIContent{}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		return json.Unmarshal(trimmed, &c.Text)
	}
	var parts []openAIContentPart
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return err
	}
	var text, reasoning strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "text":
			text.WriteString(p.Text)
		case "thinking":
			// Mistral documents thinking as an array of text parts; the
			// same decoder also takes a plain string there.
			var inner openAIContent
			if err := inner.UnmarshalJSON(p.Thinking); err != nil {
				return err
			}
			reasoning.WriteString(inner.Text)
		}
	}
	c.Text, c.Reasoning = text.String(), reasoning.String()
	return nil
}

// openAIResponseMessage is the assistant message of a non-streaming
// response. It is separate from openAIMessage because requests always
// send content as a string.
type openAIResponseMessage struct {
	Role      string           `json:"role"`
	Content   openAIContent    `json:"content"`
	ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
	openAIReasoningFields
}

// openAIReasoningFields are the separate reasoning fields of a message or
// delta. DeepSeek, vLLM and llama.cpp send reasoning_content; vLLM (newer
// releases), Groq and OpenRouter send reasoning.
type openAIReasoningFields struct {
	ReasoningContent string `json:"reasoning_content,omitempty"`
	Reasoning        string `json:"reasoning,omitempty"`
}

// text returns the reasoning carried in the separate fields.
func (r openAIReasoningFields) text() string {
	if r.ReasoningContent != "" {
		return r.ReasoningContent
	}
	return r.Reasoning
}

type openAIChoice struct {
	Index        int                   `json:"index"`
	Message      openAIResponseMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type openAIResponse struct {
	ID      string         `json:"id"`
	Choices []openAIChoice `json:"choices"`
	Usage   *openAIUsage   `json:"usage,omitempty"`
}

type openAIStreamChoice struct {
	Index int `json:"index"`
	Delta struct {
		Content   openAIContent    `json:"content"`
		Role      string           `json:"role,omitempty"`
		ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
		openAIReasoningFields
	} `json:"delta"`
	FinishReason string `json:"finish_reason,omitempty"`
}

type openAIStreamChunk struct {
	Choices []openAIStreamChoice `json:"choices"`
	Usage   *openAIUsage         `json:"usage,omitempty"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// buildOpenAIRequest converts pb.PredictOptions into the OpenAI Chat
// Completions request body. Prefers Messages when non-empty; falls
// back to wrapping Prompt as a single user message so plain
// /completions-style calls still work in translate mode.
func buildOpenAIRequest(opts *pb.PredictOptions, cfg *proxyConfig, stream bool) ([]byte, error) {
	req := openAIRequest{
		Model:      modelName(cfg, opts),
		Stream:     stream,
		Stop:       opts.GetStopPrompts(),
		Tools:      collapseNullableTypes(parseRawJSON(opts.GetTools())),
		ToolChoice: parseRawJSON(opts.GetToolChoice()),
	}
	// Do not forward temperature/top_p. Newer OpenAI reasoning models reject
	// temperature as deprecated, and clients typically send only default
	// sampling values rather than user intent — let the upstream apply its
	// own defaults.
	if stream {
		req.StreamOptions = &openAIStreamOptions{IncludeUsage: true}
	}
	if n := opts.GetTokens(); n > 0 {
		req.MaxTokens = &n
	}
	if p := opts.GetFrequencyPenalty(); p != 0 {
		v := float64(p)
		req.FrequencyPenalty = &v
	}
	if p := opts.GetPresencePenalty(); p != 0 {
		v := float64(p)
		req.PresencePenalty = &v
	}

	for _, m := range opts.GetMessages() {
		msg := openAIMessage{
			Role:       m.GetRole(),
			Content:    m.GetContent(),
			Name:       m.GetName(),
			ToolCallID: m.GetToolCallId(),
		}
		// Pre-existing tool_calls arrive as a JSON string from the
		// upstream caller's previous assistant turn; pass-through as-is.
		if tc := m.GetToolCalls(); tc != "" {
			_ = json.Unmarshal([]byte(tc), &msg.ToolCalls)
		}
		req.Messages = append(req.Messages, msg)
	}
	// Fallback for plain Prompt requests (no Messages array). LocalAI
	// templating may have produced a flat prompt; rewrap as a single
	// user message so the upstream chat endpoint accepts it.
	if len(req.Messages) == 0 && opts.GetPrompt() != "" {
		req.Messages = []openAIMessage{{Role: "user", Content: opts.GetPrompt()}}
	}

	return json.Marshal(req)
}

// modelName picks the upstream model: upstream_model from the proxy
// config wins (operator override), else the local model name captured
// at LoadModel time. Operator sets upstream_model to map LocalAI's
// alias (e.g. "claude-strict") to the upstream's canonical name
// (e.g. "claude-3-5-sonnet-20241022").
func modelName(cfg *proxyConfig, _ *pb.PredictOptions) string {
	if cfg.upstreamModel != "" {
		return cfg.upstreamModel
	}
	return cfg.localModel
}

// collapseNullableTypes rewrites `"type": [<T>, "null"]` in tool schemas to
// `"type": <T>`. LocalAI's built-in tools get their schemas from
// github.com/google/jsonschema-go, which marks every Go slice and pointer as
// nullable. That is valid JSON Schema, but some OpenAI-compatible upstreams
// validate tool schemas against a narrower dialect and reject the whole
// request: Mistral answers 400 "Invalid tool schema: None is not of type
// 'array'" (code 3260), so an agent with any slice parameter cannot run there.
// Optional parameters stay optional through `required`, so dropping "null"
// does not change what a model may send. Unions with more than one non-null
// type are kept, only without "null". A "required" or "enum" that is null (a
// nil Go slice) is dropped for the same reason. Invalid JSON passes through
// unchanged.
func collapseNullableTypes(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	if !dropNullTypes(v) {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// dropNullTypes walks v and rewrites nullable type unions in place. It
// reports whether anything changed.
func dropNullTypes(v any) bool {
	changed := false
	switch t := v.(type) {
	case map[string]any:
		// A Go nil slice marshals to null: "required": null (seen on the
		// built-in list_files tool). Mistral rejects it like the type unions
		// ("None is not of type 'array'"); a missing list means the same.
		for _, key := range []string{"required", "enum"} {
			if v, ok := t[key]; ok && v == nil {
				delete(t, key)
				changed = true
			}
		}
		if types, ok := t["type"].([]any); ok {
			kept := make([]any, 0, len(types))
			for _, ty := range types {
				if ty != "null" {
					kept = append(kept, ty)
				}
			}
			if len(kept) != len(types) && len(kept) > 0 {
				changed = true
				if len(kept) == 1 {
					t["type"] = kept[0]
				} else {
					t["type"] = kept
				}
			}
		}
		for _, child := range t {
			if dropNullTypes(child) {
				changed = true
			}
		}
	case []any:
		for _, child := range t {
			if dropNullTypes(child) {
				changed = true
			}
		}
	}
	return changed
}

// parseRawJSON parses a JSON string into a RawMessage so it round-trips
// into the upstream body. Returns nil for empty/invalid input so the
// field is omitted (omitempty).
func parseRawJSON(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	var probe json.RawMessage
	if err := json.Unmarshal([]byte(s), &probe); err != nil {
		return nil
	}
	return probe
}

// doOpenAIRequest builds + sends the upstream request. Returns the
// raw response on success; caller handles status / body.
func (c *CloudProxy) doOpenAIRequest(ctx context.Context, cfg *proxyConfig, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.upstreamURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("cloud-proxy: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	if cfg.apiKey != "" {
		applyAuthHeader(req, cfg.provider, cfg.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cloud-proxy: upstream request: %w", err)
	}
	return resp, nil
}

// openOpenAIStream sends a streaming request and returns the response once
// the upstream has accepted it. Some OpenAI-compatible servers refuse fields
// they do not know, so a refusal that names stream_options is retried once
// without it: the stream then works, with no usage reported.
func (c *CloudProxy) openOpenAIStream(ctx context.Context, cfg *proxyConfig, body []byte) (*http.Response, error) {
	for {
		resp, err := c.doOpenAIRequest(ctx, cfg, body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 400 {
			return resp, nil
		}
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			if bytes.Contains(errBody, []byte("stream_options")) {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(body, &fields); err == nil && fields["stream_options"] != nil {
					delete(fields, "stream_options")
					if body, err = json.Marshal(fields); err != nil {
						return nil, fmt.Errorf("cloud-proxy: marshal request: %w", err)
					}
					continue
				}
			}
		}
		return nil, fmt.Errorf("cloud-proxy: upstream %d: %s", resp.StatusCode, string(errBody))
	}
}

// predictOpenAIRich is the non-streaming translate path. Returns a
// fully-populated *pb.Reply with assistant content, tool calls, and
// token usage. The gRPC server forwards the Reply verbatim.
func (c *CloudProxy) predictOpenAIRich(ctx context.Context, cfg *proxyConfig, opts *pb.PredictOptions) (*pb.Reply, error) {
	body, err := buildOpenAIRequest(opts, cfg, false)
	if err != nil {
		return nil, fmt.Errorf("cloud-proxy: marshal request: %w", err)
	}
	resp, err := c.doOpenAIRequest(ctx, cfg, body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("cloud-proxy: upstream %d: %s", resp.StatusCode, string(errBody))
	}

	var parsed openAIResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("cloud-proxy: decode response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, errors.New("cloud-proxy: upstream returned no choices")
	}

	choice := parsed.Choices[0]
	content := choice.Message.Content
	content.Reasoning += choice.Message.openAIReasoningFields.text()
	reply := &pb.Reply{
		Message: []byte(content.Text),
	}
	if parsed.Usage != nil {
		reply.PromptTokens = int32(parsed.Usage.PromptTokens)
		reply.Tokens = int32(parsed.Usage.CompletionTokens)
	}
	if len(choice.Message.ToolCalls) > 0 || content.Reasoning != "" {
		// Non-streaming: a single ChatDelta carries the full tool-call
		// set and the reasoning. Index/Name/Arguments are populated
		// together; downstream consumers don't need to assemble
		// streaming deltas. A consumer that finds a ChatDelta takes the
		// answer from it rather than from Message, so the text goes in
		// as well.
		delta := &pb.ChatDelta{Content: content.Text, ReasoningContent: content.Reasoning}
		// A non-streaming response has no "index" on its tool calls: the
		// position in the array is the identity. Without it every call gets
		// index 0 and ToolCallsFromChatDeltas glues their arguments together.
		for i, tc := range choice.Message.ToolCalls {
			delta.ToolCalls = append(delta.ToolCalls,
				newToolCallDelta(i, tc.ID, tc.Function.Name, tc.Function.Arguments))
		}
		reply.ChatDeltas = []*pb.ChatDelta{delta}
	}
	return reply, nil
}

// predictOpenAIStreamRich streams *pb.Reply chunks. Each chunk carries
// either a content delta (Message + ChatDeltas[].Content) or tool-call
// deltas (ChatDeltas[].ToolCalls). The final Reply carries usage tokens
// when the upstream sends them (stream_options.include_usage).
func (c *CloudProxy) predictOpenAIStreamRich(ctx context.Context, cfg *proxyConfig, opts *pb.PredictOptions, results chan<- *pb.Reply) error {
	body, err := buildOpenAIRequest(opts, cfg, true)
	if err != nil {
		return fmt.Errorf("cloud-proxy: marshal request: %w", err)
	}
	resp, err := c.openOpenAIStream(ctx, cfg, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			return nil
		}
		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			xlog.Debug("cloud-proxy: skip malformed SSE chunk", "error", err)
			continue
		}
		for _, ch := range chunk.Choices {
			reply := &pb.Reply{}
			text := ch.Delta.Content.Text
			reasoning := ch.Delta.Content.Reasoning + ch.Delta.openAIReasoningFields.text()
			if text != "" || reasoning != "" {
				if text != "" {
					reply.Message = []byte(text)
				}
				reply.ChatDeltas = []*pb.ChatDelta{{Content: text, ReasoningContent: reasoning}}
			}
			if len(ch.Delta.ToolCalls) > 0 {
				if len(reply.ChatDeltas) == 0 {
					reply.ChatDeltas = []*pb.ChatDelta{{}}
				}
				for _, tc := range ch.Delta.ToolCalls {
					reply.ChatDeltas[0].ToolCalls = append(reply.ChatDeltas[0].ToolCalls,
						newToolCallDelta(tc.Index, tc.ID, tc.Function.Name, tc.Function.Arguments))
				}
			}
			if reply.Message == nil && len(reply.ChatDeltas) == 0 {
				continue
			}
			if !sendReply(ctx, results, reply) {
				return ctx.Err()
			}
		}
		// OpenAI sends usage in a frame of its own when
		// stream_options.include_usage is set; Mistral, Groq and vLLM may
		// attach it to the last frame that still has a choice. The consumer
		// takes the counts from the latest Reply, so the totals go after
		// the frame's own content.
		if chunk.Usage != nil {
			if !sendReply(ctx, results, &pb.Reply{
				PromptTokens: int32(chunk.Usage.PromptTokens),
				Tokens:       int32(chunk.Usage.CompletionTokens),
			}) {
				return ctx.Err()
			}
		}
	}
	return scanner.Err()
}
