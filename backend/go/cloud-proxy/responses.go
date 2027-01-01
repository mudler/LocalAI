// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

const responsesURL = "https://api.openai.com/v1/responses"

// Decode only fields supported by ChatGPT plan inference. Unlike Predict,
// Forward can carry multimodal messages and tool history.
type chatRequest struct {
	Model         string `json:"model"`
	Stream        bool   `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Messages []struct {
		Role       string           `json:"role"`
		Content    any              `json:"content"`
		ToolCallID string           `json:"tool_call_id"`
		ToolCalls  []openAIToolCall `json:"tool_calls"`
	} `json:"messages"`
	Tools      []openAITool `json:"tools"`
	ToolChoice any          `json:"tool_choice"`
}

// The frontend sends a single frame after PII filtering. Never use a
// request-supplied path, header or URL with a ChatGPT access token.
func (c *CloudProxy) forwardResponses(ctx context.Context, cfg *proxyConfig, first *pb.ForwardRequest, out chan<- *pb.ForwardReply) error {
	fail := func(status int, message string) error {
		out <- &pb.ForwardReply{Status: int32(status), Headers: []*pb.ForwardHeader{{Name: "Content-Type", Value: "application/json"}}}
		if message != "" {
			data, _ := json.Marshal(map[string]any{"error": map[string]string{"message": message}})
			out <- &pb.ForwardReply{BodyChunk: data}
		}
		return nil
	}
	if first.GetOpenaiAccessToken() == "" {
		return fail(http.StatusUnauthorized, "")
	}
	var in chatRequest
	var body []byte
	var err error
	native := first.GetPath() == "/v1/responses"
	if native {
		body, err = nativeResponsesBody(first.GetBodyChunk(), cfg.upstreamModel)
	} else if err = json.Unmarshal(first.GetBodyChunk(), &in); err == nil {
		body, err = responsesBody(&in, cfg.upstreamModel)
	}
	if err != nil {
		return fail(http.StatusBadRequest, "Unsupported ChatGPT request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, responsesURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+first.GetOpenaiAccessToken())
	resp, err := c.responses.Do(req)
	if err != nil {
		return errors.New("OpenAI request failed")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return fail(http.StatusUnauthorized, "")
	case http.StatusTooManyRequests:
		return fail(http.StatusTooManyRequests, "ChatGPT usage limit reached")
	default:
		return fail(http.StatusBadGateway, "OpenAI refused the inference request")
	}

	if native {
		out <- &pb.ForwardReply{Status: http.StatusOK, Headers: []*pb.ForwardHeader{{Name: "Content-Type", Value: "text/event-stream"}}}
		return sendBody(resp.Body, out)
	}

	// Delay the status until the first valid chunk. A failed buffered
	// response must not commit a 200 before the stream completes.
	started := false
	return writeChatResponse(&in, resp, func(data []byte) {
		if !started {
			contentType := "application/json"
			if in.Stream {
				contentType = "text/event-stream"
			}
			out <- &pb.ForwardReply{Status: http.StatusOK, Headers: []*pb.ForwardHeader{{Name: "Content-Type", Value: contentType}}}
			started = true
		}
		out <- &pb.ForwardReply{BodyChunk: data}
	})
}

// ChatGPT plan access accepts streaming, stateless Responses requests only.
// Build a fresh body so clients cannot override storage or supply server-side
// tool definitions, previous_response_id, or a different destination.
func responsesBody(in *chatRequest, model string) ([]byte, error) {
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
			items = append(items, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Function.Name, "arguments": call.Function.Arguments})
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
		switch choice := in.ToolChoice.(type) {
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
func writeChatResponse(in *chatRequest, upstream *http.Response, send func([]byte)) error {
	decoder := ssestream.NewDecoder(upstream)
	id := "chatcmpl-" + uuid.NewString()
	created := time.Now().Unix()
	var text strings.Builder
	var calls []map[string]any
	emit := func(body map[string]any) error {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		if in.Stream {
			data = fmt.Appendf(nil, "data: %s\n\n", data)
		}
		send(data)
		return nil
	}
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
		return emit(body)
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
			call := map[string]any{"index": len(calls), "id": event.Item.CallID, "type": "function", "function": map[string]string{"name": event.Item.Name, "arguments": event.Item.Arguments}}
			calls = append(calls, call)
			if in.Stream {
				if err := output(map[string]any{"tool_calls": []any{call}}, nil, nil); err != nil {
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
			if in.StreamOptions.IncludeUsage {
				if err := emit(map[string]any{"id": id, "model": in.Model, "created": created, "object": "chat.completion.chunk", "choices": []any{}, "usage": usage}); err != nil {
					return err
				}
			}
			send([]byte("data: [DONE]\n\n"))
			return nil
		case "response.failed", "error":
			return errors.New("OpenAI inference failed")
		}
	}
	return errors.New("OpenAI stream ended before completion")
}
