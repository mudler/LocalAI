package schema

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/mudler/xlog"
)

// AnthropicSystemParam accepts system as string or array of content blocks (SDK sends array).
type AnthropicSystemParam string

// UnmarshalJSON accepts string or array of blocks with "text" field.
func (s *AnthropicSystemParam) UnmarshalJSON(data []byte) error {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch v := raw.(type) {
	case string:
		*s = AnthropicSystemParam(v)
		return nil
	case []any:
		var out string
		for _, block := range v {
			if m, ok := block.(map[string]any); ok && m["type"] == "text" {
				if t, ok := m["text"].(string); ok {
					out += t
				}
			}
		}
		*s = AnthropicSystemParam(out)
		return nil
	}
	return nil
}

// AnthropicRequest represents a request to the Anthropic Messages API
// https://docs.anthropic.com/claude/reference/messages_post
type AnthropicRequest struct {
	Model         string               `json:"model"`
	Messages      []AnthropicMessage   `json:"messages"`
	MaxTokens     int                  `json:"max_tokens"`
	Metadata      map[string]string    `json:"metadata,omitempty"`
	StopSequences []string             `json:"stop_sequences,omitempty"`
	Stream        bool                 `json:"stream,omitempty"`
	System        AnthropicSystemParam `json:"system,omitempty"`
	Temperature   *float64             `json:"temperature,omitempty"`
	TopK          *int                 `json:"top_k,omitempty"`
	TopP          *float64             `json:"top_p,omitempty"`
	Tools         []AnthropicTool      `json:"tools,omitempty"`
	ToolChoice    any                  `json:"tool_choice,omitempty"`

	// Thinking gates extended-thinking output. We only surface thinking
	// content blocks when the client explicitly opts in, matching Anthropic's
	// API where thinking is off unless requested.
	Thinking *AnthropicThinkingParam `json:"thinking,omitempty"`

	// Internal fields for request handling
	Context context.Context    `json:"-"`
	Cancel  context.CancelFunc `json:"-"`

	// raw is the JSON the request was decoded from, for PassthroughJSON.
	raw json.RawMessage
}

type plainAnthropicRequest AnthropicRequest

func (ar *AnthropicRequest) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*plainAnthropicRequest)(ar)); err != nil {
		return err
	}
	ar.raw = append(json.RawMessage(nil), data...)
	return nil
}

// PassthroughJSON returns the request as the client sent it, for an upstream
// that speaks the Messages API itself: fields this struct does not know, or
// knows only in part (cache_control on system blocks and tools, server tool
// types, output_config, ...), stay as they came. A field changed since
// decoding is taken from the struct. Once the messages were changed (the PII
// filter redacted them), nothing is taken from the client's JSON: a part that
// is not known here may repeat the redacted text.
func (ar *AnthropicRequest) PassthroughJSON() ([]byte, error) {
	typed, err := json.Marshal(ar)
	if err != nil || len(ar.raw) == 0 {
		return typed, err
	}
	var original plainAnthropicRequest
	if err := json.Unmarshal(ar.raw, &original); err != nil {
		return nil, err
	}
	decoded, err := json.Marshal(original)
	if err != nil {
		return nil, err
	}
	var now, before, out map[string]json.RawMessage
	for _, p := range []struct {
		data []byte
		into *map[string]json.RawMessage
	}{{typed, &now}, {decoded, &before}, {ar.raw, &out}} {
		if err := json.Unmarshal(p.data, p.into); err != nil {
			return nil, err
		}
	}
	if !bytes.Equal(now["messages"], before["messages"]) {
		for name := range now {
			if _, sent := out[name]; !sent && bytes.Equal(now[name], before[name]) {
				delete(now, name)
			}
		}
		for name := range out {
			if _, known := now[name]; !known {
				xlog.Debug("anthropic passthrough: the messages were redacted, field not forwarded", "field", name)
			}
		}
		return json.Marshal(now)
	}
	for _, name := range anthropicRequestFields {
		// encoding/json matches names in any case. Such a spelling reaches the
		// upstream only through the struct, never beside the exact name.
		respelled := false
		for key := range out {
			if key != name && strings.EqualFold(key, name) {
				delete(out, key)
				respelled = true
			}
		}
		if !respelled && bytes.Equal(now[name], before[name]) {
			continue
		}
		if value, ok := now[name]; ok {
			out[name] = value
		} else {
			delete(out, name)
		}
	}
	// The messages always come from the struct, which is what the PII filter
	// scans. A message with both "content" and "Content" has only one of them
	// scanned, so the client's JSON must not reach the upstream.
	if messages, ok := now["messages"]; ok {
		out["messages"] = messages
	}
	return json.Marshal(out)
}

// anthropicRequestFields are the JSON names of AnthropicRequest's fields.
var anthropicRequestFields = func() []string {
	var names []string
	t := reflect.TypeFor[AnthropicRequest]()
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}()

// AnthropicThinkingParam is the request-side extended-thinking toggle.
type AnthropicThinkingParam struct {
	Type         string `json:"type"` // "enabled" | "adaptive" | "disabled"
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

// ModelName implements the LocalAIRequest interface
func (ar *AnthropicRequest) ModelName(s *string) string {
	if s != nil {
		ar.Model = *s
	}
	return ar.Model
}

// AnthropicTool represents a tool definition in the Anthropic format
type AnthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
	// ParameterOrder is the JSON InputSchema was decoded from, for its key
	// order (see jsonorder).
	ParameterOrder json.RawMessage `json:"-"`
}

func (t *AnthropicTool) UnmarshalJSON(data []byte) error {
	type plain AnthropicTool
	if err := json.Unmarshal(data, (*plain)(t)); err != nil {
		return err
	}
	var raw struct {
		InputSchema json.RawMessage `json:"input_schema"`
	}
	err := json.Unmarshal(data, &raw)
	t.ParameterOrder = raw.InputSchema
	return err
}

// AnthropicMessage represents a message in the Anthropic format
type AnthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// AnthropicContentBlock represents a content block in an Anthropic message
type AnthropicContentBlock struct {
	Type      string                `json:"type"`
	Text      string                `json:"text"`
	Source    *AnthropicImageSource `json:"source,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     map[string]any        `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   any                   `json:"content,omitempty"`
	IsError   *bool                 `json:"is_error,omitempty"`
	Thinking  string                `json:"thinking,omitempty"`
	Signature string                `json:"signature,omitempty"`
}

// AnthropicImageSource represents an image source in Anthropic format
type AnthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// AnthropicResponse represents a response from the Anthropic Messages API
type AnthropicResponse struct {
	ID           string                  `json:"id"`
	Type         string                  `json:"type"`
	Role         string                  `json:"role"`
	Content      []AnthropicContentBlock `json:"content"`
	Model        string                  `json:"model"`
	StopReason   *string                 `json:"stop_reason"`
	StopSequence *string                 `json:"stop_sequence,omitempty"`
	Usage        AnthropicUsage          `json:"usage"`
}

// AnthropicCountTokensResponse is the answer of /v1/messages/count_tokens
type AnthropicCountTokensResponse struct {
	InputTokens int `json:"input_tokens"`
}

// AnthropicUsage represents token usage in Anthropic format
type AnthropicUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// AnthropicStreamEvent represents a streaming event from the Anthropic API
type AnthropicStreamEvent struct {
	Type         string                  `json:"type"`
	Index        *int                    `json:"index,omitempty"`
	ContentBlock *AnthropicContentBlock  `json:"content_block,omitempty"`
	Delta        *AnthropicStreamDelta   `json:"delta,omitempty"`
	Message      *AnthropicStreamMessage `json:"message,omitempty"`
	Usage        *AnthropicUsage         `json:"usage,omitempty"`
	Error        *AnthropicError         `json:"error,omitempty"`
}

// AnthropicStreamDelta represents the delta in a streaming response
type AnthropicStreamDelta struct {
	Type         string  `json:"type,omitempty"`
	Text         string  `json:"text,omitempty"`
	PartialJSON  string  `json:"partial_json,omitempty"`
	StopReason   *string `json:"stop_reason,omitempty"`
	StopSequence *string `json:"stop_sequence,omitempty"`
	Thinking     string  `json:"thinking,omitempty"`
	Signature    string  `json:"signature,omitempty"`
}

// AnthropicStreamMessage represents the message object in streaming events
type AnthropicStreamMessage struct {
	ID           string                  `json:"id"`
	Type         string                  `json:"type"`
	Role         string                  `json:"role"`
	Content      []AnthropicContentBlock `json:"content"`
	Model        string                  `json:"model"`
	StopReason   *string                 `json:"stop_reason"`
	StopSequence *string                 `json:"stop_sequence,omitempty"`
	Usage        AnthropicUsage          `json:"usage"`
}

// AnthropicErrorResponse represents an error response from the Anthropic API
type AnthropicErrorResponse struct {
	Type  string         `json:"type"`
	Error AnthropicError `json:"error"`
}

// AnthropicError represents an error in the Anthropic format
type AnthropicError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// GetStringContent extracts the string content from an AnthropicMessage
// Content can be either a string or an array of content blocks
func (m *AnthropicMessage) GetStringContent() string {
	switch content := m.Content.(type) {
	case string:
		return content
	case []any:
		var result string
		for _, block := range content {
			if blockMap, ok := block.(map[string]any); ok {
				if blockMap["type"] == "text" {
					if text, ok := blockMap["text"].(string); ok {
						result += text
					}
				}
			}
		}
		return result
	}
	return ""
}

// GetContentBlocks extracts content blocks from an AnthropicMessage
func (m *AnthropicMessage) GetContentBlocks() []AnthropicContentBlock {
	switch content := m.Content.(type) {
	case string:
		return []AnthropicContentBlock{{Type: "text", Text: content}}
	case []any:
		var blocks []AnthropicContentBlock
		for _, block := range content {
			if blockMap, ok := block.(map[string]any); ok {
				cb := AnthropicContentBlock{}
				data, err := json.Marshal(blockMap)
				if err != nil {
					continue
				}
				if err := json.Unmarshal(data, &cb); err != nil {
					continue
				}
				blocks = append(blocks, cb)
			}
		}
		return blocks
	}
	return nil
}
