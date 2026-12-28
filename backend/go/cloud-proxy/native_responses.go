// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"encoding/json"
	"errors"
)

// ChatGPT plan inference is stateless even when the LocalAI client wants
// storage. Keep the native items (including reasoning and tool calls) intact.
// Only fields supported by the plan go to OpenAI.
func nativeResponsesBody(raw []byte, model string) ([]byte, error) {
	var req map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return nil, err
	}
	if model == "" {
		model, _ = req["model"].(string)
	}
	out := map[string]any{"model": model, "stream": true, "store": false}
	for _, k := range []string{"instructions", "reasoning", "include", "parallel_tool_calls", "tool_choice", "text"} {
		if v, ok := req[k]; ok {
			out[k] = v
		}
	}
	if f, ok := req["text_format"]; ok && out["text"] == nil {
		out["text"] = map[string]any{"format": f}
	}
	items, ok := req["input"].([]any)
	if !ok {
		return nil, errors.New("expected Responses input items")
	}
	for _, v := range items {
		item, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("invalid Responses item")
		}
		switch item["type"] {
		case nil, "message":
			if item["role"] == "system" {
				item["role"] = "developer"
			}
		case "function_call", "function_call_output", "reasoning", "input_image", "input_file", "web_search_call":
		default:
			return nil, errors.New("unsupported Responses item")
		}
		// Local item IDs are not references in the provider's store.
		delete(item, "id")
		if item["type"] != "function_call" {
			delete(item, "arguments")
		}
		if item["type"] != "reasoning" {
			delete(item, "summary")
		}
	}
	var functions, tools []any
	entries, _ := req["tools"].([]any)
	for _, v := range entries {
		tool, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("invalid Responses tool")
		}
		switch tool["type"] {
		case "function":
			functions = append(functions, tool)
		case "namespace", "web_search":
			delete(tool, "strict")
			if tool["type"] == "web_search" {
				delete(tool, "name")
			}
			tools = append(tools, tool)
		default:
			return nil, errors.New("unsupported ChatGPT tool")
		}
	}
	if len(functions) > 0 {
		items = append([]any{map[string]any{"type": "additional_tools", "role": "developer", "tools": functions}}, items...)
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	out["input"] = items
	return json.Marshal(out)
}
