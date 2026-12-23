// SPDX-License-Identifier: MIT

package cloudproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

// ChatGPT plan access accepts streaming, stateless Responses requests only.
// Build a fresh body so clients cannot override storage or supply server-side
// tool definitions, previous_response_id, or a different destination.
func responsesBody(in *schema.OpenAIRequest, model string) ([]byte, error) {
	if model == "" {
		model = in.Model
	}
	var items []map[string]any
	for _, m := range in.Messages {
		if m.Role == "system" {
			m.Role = "developer"
		}
		if m.Role == "tool" {
			output, ok := m.Content.(string)
			if !ok || m.ToolCallID == "" {
				return nil, errors.New("invalid function output")
			}
			items = append(items, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": output})
			continue
		}
		var content any
		switch v := m.Content.(type) {
		case string:
			content = v
		case []any:
			parts := make([]map[string]any, 0, len(v))
			for _, raw := range v {
				part, _ := raw.(map[string]any)
				switch part["type"] {
				case "text":
					kind := "input_text"
					if m.Role == "assistant" {
						kind = "output_text"
					}
					parts = append(parts, map[string]any{"type": kind, "text": part["text"]})
				case "image_url":
					image, _ := part["image_url"].(map[string]any)
					parts = append(parts, map[string]any{"type": "input_image", "image_url": image["url"]})
				default:
					return nil, errors.New("unsupported ChatGPT message part")
				}
			}
			content = parts
		case nil:
		default:
			return nil, errors.New("unsupported ChatGPT message")
		}
		if content != nil && content != "" {
			items = append(items, map[string]any{"role": m.Role, "content": content})
		}
		for _, call := range m.ToolCalls {
			items = append(items, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.FunctionCall.Name, "arguments": call.FunctionCall.Arguments})
		}
	}
	out := map[string]any{"model": model, "store": false, "stream": true, "input": items}
	if len(in.Tools) > 0 {
		tools := make([]map[string]any, 0, len(in.Tools))
		for _, tool := range in.Tools {
			if tool.Type != "function" {
				return nil, errors.New("only function tools are supported")
			}
			f := tool.Function
			tools = append(tools, map[string]any{"type": "function", "name": f.Name, "description": f.Description, "parameters": f.Parameters, "strict": f.Strict})
		}
		// Plan usage exposes functions through an additional_tools input item.
		out["input"] = append([]map[string]any{{"type": "additional_tools", "role": "developer", "tools": tools}}, items...)
		switch choice := in.ToolsChoice.(type) {
		case string:
			out["tool_choice"] = choice
		case map[string]any:
			fn, _ := choice["function"].(map[string]any)
			out["tool_choice"] = map[string]any{"type": "function", "name": fn["name"]}
		}
	}
	return json.Marshal(out)
}

type responseEvent struct {
	Type  string
	Delta string
	Item  struct {
		Type, Name, Arguments string
		CallID                string `json:"call_id"`
	}
	Response struct {
		Usage struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Total  int `json:"total_tokens"`
		}
	}
}

// A function call arrives in full on output_item.done. Waiting for that event
// avoids duplicating argument deltas or using an output index as a call index.
func writeChatResponse(c echo.Context, in *schema.OpenAIRequest, upstream *http.Response) error {
	decoder := ssestream.NewDecoder(upstream)
	id := "chatcmpl-" + uuid.NewString()
	created := time.Now().Unix()
	var text strings.Builder
	var calls []schema.ToolCall
	output := func(message map[string]any, finish any, usage any) error {
		key, object := "message", "chat.completion"
		if in.Stream {
			key, object = "delta", "chat.completion.chunk"
		}
		choice := map[string]any{"index": 0, key: message, "finish_reason": finish}
		body := map[string]any{"id": id, "created": created, "model": in.Model, "object": object, "choices": []any{choice}}
		if usage != nil {
			body["usage"] = usage
		}
		if !in.Stream {
			return c.JSON(http.StatusOK, body)
		}
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		c.Response().Header().Set("Content-Type", "text/event-stream")
		if _, err = fmt.Fprintf(c.Response(), "data: %s\n\n", data); err != nil {
			return err
		}
		c.Response().Flush()
		return nil
	}
	for decoder.Next() {
		var event responseEvent
		if err := json.Unmarshal(decoder.Event().Data, &event); err != nil {
			return errors.New("invalid OpenAI stream")
		}
		switch event.Type {
		case "response.created":
			if in.Stream {
				if err := output(map[string]any{"role": "assistant"}, nil, nil); err != nil {
					return err
				}
			}
		case "response.output_text.delta", "response.refusal.delta":
			if in.Stream {
				if err := output(map[string]any{"content": event.Delta}, nil, nil); err != nil {
					return err
				}
			} else {
				text.WriteString(event.Delta)
			}
		case "response.output_item.done":
			if event.Item.Type != "function_call" {
				continue
			}
			call := schema.ToolCall{Index: len(calls), ID: event.Item.CallID, Type: "function", FunctionCall: schema.FunctionCall{Name: event.Item.Name, Arguments: event.Item.Arguments}}
			calls = append(calls, call)
			if in.Stream {
				if err := output(map[string]any{"tool_calls": []schema.ToolCall{call}}, nil, nil); err != nil {
					return err
				}
			}
		case "response.completed", "response.incomplete":
			finish := "stop"
			if len(calls) > 0 {
				finish = "tool_calls"
			}
			if event.Type == "response.incomplete" {
				finish = "length"
			}
			u := event.Response.Usage
			usage := map[string]int{"prompt_tokens": u.Input, "completion_tokens": u.Output, "total_tokens": u.Total}
			if !in.Stream {
				msg := map[string]any{"role": "assistant", "content": text.String()}
				if len(calls) > 0 {
					msg["tool_calls"] = calls
				}
				return output(msg, finish, usage)
			}
			if err := output(map[string]any{}, finish, nil); err != nil {
				return err
			}
			if in.StreamOptions != nil && in.StreamOptions.IncludeUsage {
				data, err := json.Marshal(map[string]any{"id": id, "model": in.Model, "created": created, "object": "chat.completion.chunk", "choices": []any{}, "usage": usage})
				if err != nil {
					return err
				}
				if _, err = fmt.Fprintf(c.Response(), "data: %s\n\n", data); err != nil {
					return err
				}
			}
			_, err := io.WriteString(c.Response(), "data: [DONE]\n\n")
			return err
		case "response.failed", "error":
			return errors.New("OpenAI inference failed")
		}
	}
	return errors.New("OpenAI stream ended before completion")
}
