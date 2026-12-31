package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// chatRequest turns the proto messages into the OpenAI chat request Basalt's
// server reads, so its own code renders the prompt with the model's template,
// tools and thinking switch.
func chatRequest(opts *pb.PredictOptions) (map[string]any, error) {
	req := map[string]any{}
	tools, err := parseJSONArg("tools", opts.GetTools())
	if err != nil {
		return nil, err
	}
	if tools != nil {
		req["tools"] = tools
		if c := toolChoice(opts.GetToolChoice()); c != nil {
			req["tool_choice"] = c
		}
	}
	kwargs := map[string]any{}
	switch strings.ToLower(opts.GetMetadata()["enable_thinking"]) {
	case "true", "1":
		kwargs["enable_thinking"] = true
	case "false", "0":
		kwargs["enable_thinking"] = false
	}
	if len(kwargs) > 0 {
		req["chat_template_kwargs"] = kwargs
	}
	if e := opts.GetMetadata()["reasoning_effort"]; e != "" {
		req["reasoning_effort"] = e
	}
	if f, err := parseJSONArg("response_format", opts.GetMetadata()["response_format"]); err != nil {
		return nil, err
	} else if f != nil {
		req["response_format"] = f
	}
	msgs := make([]map[string]any, 0, len(opts.GetMessages()))
	for _, m := range opts.GetMessages() {
		msg := map[string]any{"role": m.GetRole(), "content": m.GetContent()}
		if m.GetName() != "" {
			msg["name"] = m.GetName()
		}
		if m.GetToolCallId() != "" {
			msg["tool_call_id"] = m.GetToolCallId()
		}
		if m.GetReasoningContent() != "" {
			msg["reasoning_content"] = m.GetReasoningContent()
		}
		if tc := m.GetToolCalls(); tc != "" {
			var calls any
			if err := json.Unmarshal([]byte(tc), &calls); err != nil {
				return nil, fmt.Errorf("basalt: tool_calls of a %s message is not valid JSON: %w", m.GetRole(), err)
			}
			msg["tool_calls"] = calls
		}
		msgs = append(msgs, msg)
	}
	req["messages"] = msgs
	return req, nil
}

// toolChoice reads LocalAI's tool_choice: a JSON string, a JSON object, or a
// bare word.
func toolChoice(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		return v
	}
	return s
}

// addSampling puts the request's sampling into the OpenAI fields Basalt reads.
// A field LocalAI leaves at zero is left out, so the model file's defaults
// apply to it.
func addSampling(req map[string]any, opts *pb.PredictOptions) error {
	f := func(name string, v float32) { req[name] = float64(v) }
	f("temperature", opts.GetTemperature()) // 0 is greedy, as in LocalAI
	if p := opts.GetTopP(); p > 0 && p <= 1 {
		f("top_p", p)
	}
	if k := opts.GetTopK(); k > 0 {
		req["top_k"] = int(k)
	}
	if p := opts.GetMinP(); p > 0 {
		f("min_p", p)
	}
	if p := opts.GetPenalty(); p > 0 && p != 1 {
		f("repetition_penalty", p)
	}
	if p := opts.GetFrequencyPenalty(); p != 0 {
		f("frequency_penalty", p)
	}
	if p := opts.GetPresencePenalty(); p != 0 {
		f("presence_penalty", p)
	}
	if n := opts.GetRepeat(); n > 0 {
		req["penalty_last_n"] = int(n)
	}
	if s := opts.GetSeed(); s > 0 {
		req["seed"] = int(s)
	}
	if n := opts.GetTokens(); n > 0 {
		req["max_tokens"] = int(n)
	}
	if stops := nonEmpty(opts.GetStopPrompts()); len(stops) > 0 {
		req["stop"] = stops
	}
	if k := logprobsK(opts); k >= 0 {
		req["logprobs"] = true
		req["top_logprobs"] = k
	}
	if raw := strings.TrimSpace(opts.GetLogitBias()); raw != "" {
		var m map[string]float64
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return fmt.Errorf("basalt: logit_bias is not a JSON object of token id to bias: %w", err)
		}
		for id := range m {
			if _, err := strconv.Atoi(id); err != nil {
				return fmt.Errorf("basalt: logit_bias: %q is not a token id", id)
			}
		}
		if len(m) > 0 {
			req["logit_bias"] = m
		}
	}
	return nil
}

// nonEmpty drops empty stop strings; OpenAI allows at most four, and Basalt
// refuses more, so LocalAI's extra ones are matched by the backend alone.
func nonEmpty(v []string) []string {
	var out []string
	for _, s := range v {
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}
