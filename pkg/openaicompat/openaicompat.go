// Package openaicompat translates the gRPC predict calls of a backend into
// requests to a server with an OpenAI-compatible API, and its answers back.
//
// A chat with structured messages goes to /v1/chat/completions, so the
// server renders the model's chat template and parses its tool calls and
// reasoning; anything else goes to /v1/completions. The answer comes back
// as Reply values whose ChatDeltas carry the parsed content, reasoning and
// tool calls, as the llama.cpp backend returns its autoparser output.
//
// What one server does differently from another is a field of Settings.
package openaicompat

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// Settings are what a backend tells the translation about its server.
type Settings struct {
	// Backend starts every error, as in "colibri: ...".
	Backend string
	// Server names the server in errors, as in "coli serve answered 400".
	Server string
	// MaxCompletionLogprobs, when above zero, refuses a completion that
	// asks for more logprobs than the server returns.
	MaxCompletionLogprobs int32
	// FullSampling sends top_p, top_k and min_p as the request carries
	// them, 0 included, and the seed, for a server whose sampler takes
	// them as they come. Otherwise top_p is sent only in (0, 1], and top_k,
	// min_p and the seed are left out.
	FullSampling bool
	// DropLogits leaves out logit_bias and logprobs, which the server
	// does not use.
	DropLogits bool
	// Think is how the metadata enable_thinking is sent.
	Think ThinkStyle
	// ReasoningEfforts, when set, are the reasoning_effort values the
	// server takes; another value is left out instead of being refused by
	// the server.
	ReasoningEfforts []string
	// DropUnsupported drops what the body cannot carry (a grammar and media
	// on every request, tools on one without structured messages) instead of
	// refusing the request, for a backend that answers such requests without
	// them.
	DropUnsupported bool
	// PlainThinksOnRequest, with ThinkField, sends think: false with a
	// request without structured messages unless its metadata turns
	// thinking on, for a server that renders a plain prompt as a chat,
	// which would think by default.
	PlainThinksOnRequest bool
}

// ThinkStyle is how a request asks the server to think or not.
type ThinkStyle int

const (
	// ThinkTopLevel sends enable_thinking as a top-level boolean and
	// refuses a value that is not one.
	ThinkTopLevel ThinkStyle = iota
	// ThinkField sends it as the boolean think, on only for "true" or "1",
	// and sends reasoning_effort only while thinking is not off.
	ThinkField
)

// Wire types of the OpenAI-compatible API. Only the fields the translation
// reads or writes are modelled.

// ChatMessage is one message of a chat request.
type ChatMessage struct {
	Role             string          `json:"role"`
	Content          string          `json:"content"`
	Name             string          `json:"name,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        json.RawMessage `json:"tool_calls,omitempty"`
}

// StreamOptions asks a stream for its usage in the last chunk.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// Request is the body of a chat or completions request.
type Request struct {
	Model string `json:"model"`

	Messages []ChatMessage `json:"messages,omitempty"`
	Prompt   *string       `json:"prompt,omitempty"`

	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`

	MaxTokens   *int32   `json:"max_tokens,omitempty"`
	Temperature *float32 `json:"temperature,omitempty"`
	TopP        *float32 `json:"top_p,omitempty"`
	TopK        *int32   `json:"top_k,omitempty"`
	MinP        *float32 `json:"min_p,omitempty"`
	Seed        *int32   `json:"seed,omitempty"`
	Stop        []string `json:"stop,omitempty"`

	Tools      json.RawMessage `json:"tools,omitempty"`
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"`

	EnableThinking  *bool  `json:"enable_thinking,omitempty"`
	Think           *bool  `json:"think,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`

	// Chat takes a boolean and top_logprobs, completions an integer count.
	Logprobs    any    `json:"logprobs,omitempty"`
	TopLogprobs *int32 `json:"top_logprobs,omitempty"`

	LogitBias json.RawMessage `json:"logit_bias,omitempty"`
}

// ToolCall is a tool call of an answer, whole or as a streamed delta.
type ToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

// Usage counts the tokens of a request.
type Usage struct {
	PromptTokens     int32 `json:"prompt_tokens"`
	CompletionTokens int32 `json:"completion_tokens"`
}

// Choice is one choice of an answer or of a stream chunk.
type Choice struct {
	Message struct {
		Content          *string    `json:"content"`
		ReasoningContent string     `json:"reasoning_content"`
		ToolCalls        []ToolCall `json:"tool_calls"`
	} `json:"message"`
	Delta struct {
		Content          string     `json:"content"`
		ReasoningContent string     `json:"reasoning_content"`
		ToolCalls        []ToolCall `json:"tool_calls"`
	} `json:"delta"`
	Text         string          `json:"text"`
	Logprobs     json.RawMessage `json:"logprobs"`
	FinishReason *string         `json:"finish_reason"`
}

// Response is a whole answer, a stream chunk or an error answer.
type Response struct {
	Choices []Choice  `json:"choices"`
	Usage   *Usage    `json:"usage"`
	Error   *APIError `json:"error"`
}

// APIError is the error object of an error answer.
type APIError struct {
	Message string `json:"message"`
	Code    any    `json:"code"`
	Param   any    `json:"param"`
}

// IsChat reports whether a request goes to /v1/chat/completions: LocalAI
// hands over the structured messages and the server renders them with the
// model's own chat template and parses its tool calls.
func IsChat(opts *pb.PredictOptions) bool {
	return opts.GetUseTokenizerTemplate() && len(opts.GetMessages()) > 0
}

// CheckRequest refuses what the request body cannot carry and LocalAI only
// sends when a request asked for it, instead of answering without it.
func (s Settings) CheckRequest(opts *pb.PredictOptions) error {
	if s.DropUnsupported {
		return nil
	}
	if opts.GetGrammar() != "" {
		return fmt.Errorf("%s: grammars are not supported. For tool calls set `function.grammar.disable: true` in the model config (%s parses the model's own tool-call format); `response_format` JSON modes are not supported", s.Backend, s.Backend)
	}
	if len(opts.GetImages()) > 0 || len(opts.GetVideos()) > 0 || len(opts.GetAudios()) > 0 {
		return errors.New(s.Backend + ": image, video and audio input are not supported by this backend yet")
	}
	if n := opts.GetLogprobs(); !IsChat(opts) && s.MaxCompletionLogprobs > 0 && n > s.MaxCompletionLogprobs {
		return fmt.Errorf("%s: logprobs is at most %d, got %d", s.Backend, s.MaxCompletionLogprobs, n)
	}
	if (opts.GetTools() != "" || opts.GetToolChoice() != "") && !IsChat(opts) {
		return errors.New(s.Backend + ": tools need structured messages; set `template.use_tokenizer_template: true` in the model config")
	}
	return nil
}

// BuildRequest translates PredictOptions into a chat or completions body.
//
// Sampling settings that LocalAI fills with defaults on every request
// (top_k, min_p, repeat, presence and frequency penalties, typical_p, tfz,
// mirostat, seed) cannot be told apart from a user's choice here, so they
// are left out of the request, except top_k, min_p and the seed with
// FullSampling.
func (s Settings) BuildRequest(opts *pb.PredictOptions, model string, stream bool) ([]byte, error) {
	r := Request{Model: model, Stream: stream}
	if stream {
		r.StreamOptions = &StreamOptions{IncludeUsage: true}
	}
	if n := opts.GetTokens(); n > 0 {
		r.MaxTokens = &n
	}
	t, p := opts.GetTemperature(), opts.GetTopP()
	r.Temperature = &t
	if s.FullSampling {
		k, minP, seed := opts.GetTopK(), opts.GetMinP(), opts.GetSeed()
		r.TopP, r.TopK, r.MinP, r.Seed = &p, &k, &minP, &seed
	} else if p > 0 && p <= 1 {
		r.TopP = &p
	}
	r.Stop = opts.GetStopPrompts()
	if b := strings.TrimSpace(opts.GetLogitBias()); !s.DropLogits && b != "" && b != "{}" && b != "null" {
		r.LogitBias = json.RawMessage(b)
	}

	if IsChat(opts) {
		for _, m := range opts.GetMessages() {
			cm := ChatMessage{
				Role:             m.GetRole(),
				Content:          m.GetContent(),
				Name:             m.GetName(),
				ToolCallID:       m.GetToolCallId(),
				ReasoningContent: m.GetReasoningContent(),
			}
			if tc := strings.TrimSpace(m.GetToolCalls()); tc != "" && tc != "null" && tc != "[]" {
				if !json.Valid([]byte(tc)) {
					return nil, fmt.Errorf("%s: tool_calls of a %s message are not valid JSON", s.Backend, m.GetRole())
				}
				cm.ToolCalls = json.RawMessage(tc)
			}
			r.Messages = append(r.Messages, cm)
		}
		var err error
		if r.Tools, err = s.rawJSON("tools", opts.GetTools()); err != nil {
			return nil, err
		}
		if r.ToolChoice, err = s.toolChoice(opts.GetToolChoice()); err != nil {
			return nil, err
		}
		if err := s.thinking(opts.GetMetadata(), &r); err != nil {
			return nil, err
		}
		if !s.DropLogits && (opts.GetLogprobs() > 0 || opts.GetTopLogprobs() > 0) {
			r.Logprobs = true
			if n := opts.GetTopLogprobs(); n > 0 {
				r.TopLogprobs = &n
			}
		}
	} else {
		prompt := opts.GetPrompt()
		r.Prompt = &prompt
		if s.Think == ThinkField && s.PlainThinksOnRequest {
			md := opts.GetMetadata()
			on := md["enable_thinking"] == "true" || md["enable_thinking"] == "1"
			r.Think = &on
			if on {
				r.ReasoningEffort = s.effort(md["reasoning_effort"])
			}
		}
		if n := opts.GetLogprobs(); !s.DropLogits && n > 0 {
			r.Logprobs = n
		}
	}
	return json.Marshal(r)
}

// thinking sets the thinking fields of a chat request from its metadata.
func (s Settings) thinking(md map[string]string, r *Request) error {
	v, set := md["enable_thinking"]
	on := true
	switch {
	case !set:
	case s.Think == ThinkField:
		on = v == "true" || v == "1"
		r.Think = &on
	default:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("%s: enable_thinking must be true or false, got %q", s.Backend, v)
		}
		r.EnableThinking = &b
	}
	if s.Think == ThinkField && !on {
		return nil
	}
	r.ReasoningEffort = s.effort(md["reasoning_effort"])
	return nil
}

// effort is the reasoning_effort to send: v, or none when the server does
// not take it.
func (s Settings) effort(v string) string {
	if s.ReasoningEfforts != nil && !slices.Contains(s.ReasoningEfforts, v) {
		return ""
	}
	return v
}

func (s Settings) rawJSON(name, v string) (json.RawMessage, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "null" {
		return nil, nil
	}
	if !json.Valid([]byte(v)) {
		return nil, fmt.Errorf("%s: %s is not valid JSON", s.Backend, name)
	}
	return json.RawMessage(v), nil
}

// toolChoice accepts the JSON LocalAI sends ("auto", an object) and also a
// bare word, which some callers put in the field without quotes.
func (s Settings) toolChoice(v string) (json.RawMessage, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "", "null":
		return nil, nil
	case "auto", "none", "required":
		return json.RawMessage(strconv.Quote(v)), nil
	}
	return s.rawJSON("tool_choice", v)
}

// UpstreamError turns an error answer of the server into an error. A
// server names what it refuses (an unsupported field, a full queue), so
// its message is passed on as it is.
func (s Settings) UpstreamError(status int, body io.Reader) error {
	b, _ := io.ReadAll(io.LimitReader(body, 1<<20))
	var r Response
	if json.Unmarshal(b, &r) == nil && r.Error != nil && r.Error.Message != "" {
		msg := r.Error.Message
		if p, ok := r.Error.Param.(string); ok && p != "" {
			msg += " (param: " + p + ")"
		}
		return fmt.Errorf("%s: %s answered %d: %s", s.Backend, s.Server, status, msg)
	}
	return fmt.Errorf("%s: %s answered %d: %s", s.Backend, s.Server, status, strings.TrimSpace(string(b)))
}

func toolDeltas(calls []ToolCall) []*pb.ToolCallDelta {
	out := make([]*pb.ToolCallDelta, 0, len(calls))
	for i, c := range calls {
		idx := c.Index
		if idx == 0 && i > 0 {
			idx = i // a non-streamed list may leave index out
		}
		out = append(out, &pb.ToolCallDelta{
			Index:     int32(idx), // #nosec G115 -- tool call indexes are tiny
			Id:        c.ID,
			Name:      c.Function.Name,
			Arguments: c.Function.Arguments,
		})
	}
	return out
}

// Reply maps a non-streamed answer to a Reply. A chat answer carries one
// ChatDelta with the parsed content, reasoning and tool calls.
func (s Settings) Reply(r *Response, chat bool) (*pb.Reply, error) {
	if len(r.Choices) == 0 {
		return nil, fmt.Errorf("%s: %s returned no choices", s.Backend, s.Server)
	}
	c := r.Choices[0]
	reply := &pb.Reply{}
	if r.Usage != nil {
		reply.PromptTokens, reply.Tokens = r.Usage.PromptTokens, r.Usage.CompletionTokens
	}
	if len(c.Logprobs) > 0 && string(c.Logprobs) != "null" {
		reply.Logprobs = c.Logprobs
	}
	if !chat {
		reply.Message = []byte(c.Text)
		return reply, nil
	}
	content := ""
	if c.Message.Content != nil {
		content = *c.Message.Content
	}
	reply.Message = []byte(content)
	d := &pb.ChatDelta{Content: content, ReasoningContent: c.Message.ReasoningContent, ToolCalls: toolDeltas(c.Message.ToolCalls)}
	if d.Content != "" || d.ReasoningContent != "" || len(d.ToolCalls) > 0 {
		reply.ChatDeltas = []*pb.ChatDelta{d}
	}
	return reply, nil
}

// ReadStream reads the SSE stream of the server and calls emit for each
// chunk that carries something. The last call carries the usage. A stream
// that ends before its [DONE] is an error, since the server died or cut it.
func (s Settings) ReadStream(body io.Reader, chat bool, emit func(*pb.Reply) error) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var final *pb.Reply
	complete := false
	for sc.Scan() {
		line := sc.Text()
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue // comments (keepalives), event names, blank lines
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			complete = true
			break
		}
		if payload == "" {
			continue
		}
		var chunk Response
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return fmt.Errorf("%s: malformed stream chunk: %w", s.Backend, err)
		}
		if chunk.Error != nil {
			return fmt.Errorf("%s: %s failed while streaming: %s", s.Backend, s.Server, chunk.Error.Message)
		}
		if chunk.Usage != nil {
			final = &pb.Reply{PromptTokens: chunk.Usage.PromptTokens, Tokens: chunk.Usage.CompletionTokens}
		}
		for _, c := range chunk.Choices {
			var reply *pb.Reply
			if chat {
				d := &pb.ChatDelta{Content: c.Delta.Content, ReasoningContent: c.Delta.ReasoningContent, ToolCalls: toolDeltas(c.Delta.ToolCalls)}
				if d.Content == "" && d.ReasoningContent == "" && len(d.ToolCalls) == 0 {
					continue
				}
				// Message carries the parsed content only, as the llama.cpp
				// backend does, so tool-call markup never streams as text.
				reply = &pb.Reply{Message: []byte(d.Content), ChatDeltas: []*pb.ChatDelta{d}}
			} else {
				if c.Text == "" {
					continue
				}
				reply = &pb.Reply{Message: []byte(c.Text)}
			}
			if err := emit(reply); err != nil {
				return err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !complete {
		return fmt.Errorf("%s: the stream of %s ended before it was complete", s.Backend, s.Server)
	}
	if final != nil {
		return emit(final)
	}
	return nil
}
