package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A call to a tool the request declared is returned to the client even when
// its arguments do not fit the schema: the client refuses it and tells the
// model. A call to a tool the request did not declare is dropped. Both hold
// whether Go-side parsing found the call in the text or the C++ autoparser
// returned it. The case that prompted this: a model called a bash tool whose
// schema has "script" with {"command": ...}.
var _ = Describe("Anthropic tool calls are validated", func() {
	origInference := backend.ModelInferenceFunc
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	// modelSaysWith stubs the backend: it streams text through the token
	// callback (when there is one) and returns it with deltas as the C++
	// autoparser's ChatDeltas. With no deltas it is a backend whose parser
	// found no tool call.
	modelSaysWith := func(text string, deltas []*pb.ChatDelta) {
		backend.ModelInferenceFunc = func(
			ctx context.Context, s string, messages schema.Messages,
			images, videos, audios []string,
			loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader,
			o *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool,
			tools, toolChoice string,
			logprobs, topLogprobs *int,
			logitBias map[string]float64,
			metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(text, backend.TokenUsage{ChatDeltas: deltas})
				}
				return backend.LLMResponse{Response: text, ChatDeltas: deltas}, nil
			}, nil
		}
	}
	modelSays := func(text string) { modelSaysWith(text, nil) }
	autoparserCall := func(args string) []*pb.ChatDelta {
		return []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: args}}}}
	}

	input := &schema.AnthropicRequest{
		Model: "test-model",
		Tools: []schema.AnthropicTool{{
			Name: "bash",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"script": map[string]any{"type": "string"}},
				"required":   []any{"script"},
			},
		}},
	}

	run := func(stream bool, cfg *config.ModelConfig) string {
		funcs, _ := convertAnthropicTools(input, cfg)
		Expect(funcs).To(HaveLen(1))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		openAIReq := &schema.OpenAIRequest{Context: ctx, Cancel: cancel}
		openAIReq.Model = input.Model

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/messages", nil), rec)
		var err error
		if stream {
			err = handleAnthropicStream(c, "id1", input, cfg, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, funcs, true, nil, nil)
		} else {
			err = handleAnthropicNonStream(c, "id1", input, cfg, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, funcs, true, nil, nil)
		}
		Expect(err).ToNot(HaveOccurred())
		return rec.Body.String()
	}

	nonStream := func(cfg *config.ModelConfig) schema.AnthropicResponse {
		var resp schema.AnthropicResponse
		Expect(json.Unmarshal([]byte(run(false, cfg)), &resp)).To(Succeed())
		return resp
	}

	const badCall = `{"name": "bash", "arguments": {"command": "ls"}}`
	const unknownTool = `{"name": "rm_rf", "arguments": {"path": "/"}}`
	const unavailable = "I tried to use a tool that is not available (rm_rf). Please try again."

	autoparserTool := func(name, args string) []*pb.ChatDelta {
		return []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: name, Arguments: args}}}}
	}

	It("non-stream: returns a call to a declared tool whose arguments do not fit", func() {
		modelSays(badCall)
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("tool_use"))
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Type).To(Equal("tool_use"))
		Expect(resp.Content[0].Name).To(Equal("bash"))
		Expect(resp.Content[0].Input).To(HaveKeyWithValue("command", "ls"))
	})

	It("non-stream: keeps a call that fits", func() {
		modelSays(`{"name": "bash", "arguments": {"script": "ls"}}`)
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("tool_use"))
	})

	It("non-stream: validation disabled returns the call too", func() {
		modelSays(badCall)
		cfg := &config.ModelConfig{}
		cfg.FunctionsConfig.DisableToolCallValidation = true
		Expect(*nonStream(cfg).StopReason).To(Equal("tool_use"))
	})

	It("non-stream: answers with the model's text for a call to an undeclared tool parsed from text", func() {
		modelSays(unknownTool)
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("end_turn"))
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Type).To(Equal("text"))
		Expect(resp.Content[0].Text).To(Equal(unknownTool))
	})

	It("stream: returns a tool_use block for a call to a declared tool whose arguments do not fit", func() {
		modelSays(badCall)
		body := run(true, &config.ModelConfig{})
		Expect(strings.Count(body, `"type":"tool_use"`)).To(Equal(1))
		Expect(body).To(ContainSubstring(`"stop_reason":"tool_use"`))
		Expect(body).To(ContainSubstring(`\"command\"`))
	})

	It("stream: emits a tool_use block for a call that fits", func() {
		modelSays(`{"name": "bash", "arguments": {"script": "ls"}}`)
		Expect(run(true, &config.ModelConfig{})).To(ContainSubstring(`"tool_use"`))
	})

	It("stream: validation disabled returns the call too", func() {
		modelSays(badCall)
		cfg := &config.ModelConfig{}
		cfg.FunctionsConfig.DisableToolCallValidation = true
		Expect(strings.Contains(run(true, cfg), `"tool_use"`)).To(BeTrue())
	})

	It("stream: opens no tool_use block for a call to an undeclared tool parsed from text", func() {
		modelSays(unknownTool)
		body := run(true, &config.ModelConfig{})
		Expect(body).ToNot(ContainSubstring(`"type":"tool_use"`))
		Expect(body).To(ContainSubstring(`"stop_reason":"end_turn"`))
	})

	It("non-stream: returns the autoparser's call to a declared tool whose arguments do not fit", func() {
		modelSaysWith("", autoparserCall(`{"command":"ls"}`))
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("tool_use"))
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Type).To(Equal("tool_use"))
		Expect(resp.Content[0].Input).To(HaveKeyWithValue("command", "ls"))
	})

	DescribeTable("non-stream: wraps arguments that are not a JSON object so the input stays an object",
		func(args string) {
			modelSaysWith("", autoparserCall(args))
			resp := nonStream(&config.ModelConfig{})
			Expect(*resp.StopReason).To(Equal("tool_use"))
			Expect(resp.Content[0].Input).To(HaveKeyWithValue("raw", args))
		},
		Entry("plain text", "ls -la"),
		Entry("a JSON array", `["ls"]`),
		Entry("a JSON string", `"ls"`),
		Entry("null", `null`),
	)

	It("stream: wraps arguments that are not a JSON object", func() {
		modelSaysWith("", autoparserCall("ls -la"))
		body := run(true, &config.ModelConfig{})
		Expect(body).To(ContainSubstring(`"type":"tool_use"`))
		Expect(body).To(ContainSubstring(`"partial_json":"{\"raw\":\"ls -la\"}"`))
	})

	It("non-stream: says the tool is not available for an autoparser call to an undeclared tool", func() {
		modelSaysWith("", autoparserTool("rm_rf", `{"path":"/"}`))
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("end_turn"))
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Type).To(Equal("text"))
		Expect(resp.Content[0].Text).To(Equal(unavailable))
	})

	It("non-stream: keeps the model's text for an autoparser call to an undeclared tool", func() {
		deltas := []*pb.ChatDelta{{Content: "let me try", ToolCalls: []*pb.ToolCallDelta{{Name: "rm_rf", Arguments: `{}`}}}}
		modelSaysWith("", deltas)
		resp := nonStream(&config.ModelConfig{})
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Text).To(Equal("let me try"))
	})

	It("stream: says the tool is not available for an autoparser call to an undeclared tool", func() {
		modelSaysWith("", autoparserTool("rm_rf", `{"path":"/"}`))
		body := run(true, &config.ModelConfig{})
		Expect(body).ToNot(ContainSubstring(`"type":"tool_use"`))
		Expect(body).To(ContainSubstring(unavailable))
		Expect(body).ToNot(ContainSubstring(`path`))
		Expect(body).To(ContainSubstring(`"stop_reason":"end_turn"`))
	})

	It("non-stream: drops only the undeclared call from a mixed set", func() {
		deltas := []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{
			{Name: "rm_rf", Arguments: `{}`},
			{Index: 1, Name: "bash", Arguments: `{"command":"ls"}`},
		}}}
		modelSaysWith("", deltas)
		resp := nonStream(&config.ModelConfig{})
		Expect(*resp.StopReason).To(Equal("tool_use"))
		Expect(resp.Content).To(HaveLen(1))
		Expect(resp.Content[0].Name).To(Equal("bash"))
	})

	It("stream: emits the autoparser's call when it fits", func() {
		modelSaysWith("", autoparserCall(`{"script":"ls"}`))
		Expect(run(true, &config.ModelConfig{})).To(ContainSubstring(`"tool_use"`))
	})
})
