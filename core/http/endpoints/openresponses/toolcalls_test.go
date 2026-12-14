// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/functions"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A call to a declared tool is returned to the client even when its
// arguments do not fit the schema, so the client refuses it and tells the
// model; a call to an undeclared tool is dropped. Both hold whether Go-side
// parsing found the call in the text or llama.cpp's autoparser returned it
// (it parses the arguments as any JSON when no grammar was built). The case
// that prompted this: bash called with {"command": ...} where the schema has
// "script".
var _ = Describe("Responses tool calls are validated", func() {
	funcs := functions.Functions{{
		Name: "bash",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"script": map[string]any{"type": "string"}},
			"required":   []any{"script"},
		},
	}}
	const badCall = `{"name": "bash", "arguments": {"command": "ls"}}`
	const goodCall = `{"name": "bash", "arguments": {"script": "ls"}}`

	// modelSays stubs the backend: text streams through the token callback
	// (when there is one) and deltas, if any, come back as the autoparser's.
	modelSays := func(text string, deltas []*pb.ChatDelta) {
		orig := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = orig })
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(text, backend.TokenUsage{ChatDeltas: deltas})
				}
				return backend.LLMResponse{Response: text, ChatDeltas: deltas}, nil
			}, nil
		}
	}
	autoparserCall := func(args string) []*pb.ChatDelta {
		return []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: args}}}}
	}

	input := &schema.OpenResponsesRequest{Model: "test-model", Input: "hello"}

	nonStream := func(cfg *config.ModelConfig) *schema.ORResponseResource {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/responses", nil)
		c := echo.New().NewContext(req, rec)
		Expect(handleOpenResponsesNonStream(c, "resp_test", 1, input, cfg, nil, nil, config.NewApplicationConfig(), "hello",
			&schema.OpenAIRequest{Context: req.Context()}, funcs, true, false, nil, nil, 0, nil)).To(Succeed())
		var resp schema.ORResponseResource
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		return &resp
	}

	// stream returns the completed response and the streamed message text.
	stream := func(cfg *config.ModelConfig) (*schema.ORResponseResource, string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/responses", nil)
		c := echo.New().NewContext(req, rec)
		Expect(handleOpenResponsesStream(c, "resp_test", 1, input, cfg, nil, nil, config.NewApplicationConfig(), "hello",
			&schema.OpenAIRequest{Context: req.Context()}, funcs, true, false, nil, nil)).To(Succeed())
		var completed *schema.ORResponseResource
		var deltas strings.Builder
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
				continue
			}
			var ev schema.ORStreamEvent
			Expect(json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)).To(Succeed())
			switch ev.Type {
			case "response.output_text.delta":
				if ev.Delta != nil {
					deltas.WriteString(*ev.Delta)
				}
			case "response.completed":
				completed = ev.Response
			}
		}
		Expect(completed).NotTo(BeNil())
		return completed, deltas.String()
	}

	types := func(r *schema.ORResponseResource) []string {
		var out []string
		for _, item := range r.Output {
			out = append(out, item.Type)
		}
		return out
	}
	messageText := func(r *schema.ORResponseResource) string {
		var b strings.Builder
		for _, item := range r.Output {
			if item.Type != "message" {
				continue
			}
			raw, _ := json.Marshal(item.Content)
			var parts []schema.ORContentPart
			if json.Unmarshal(raw, &parts) == nil {
				for _, p := range parts {
					b.WriteString(p.Text)
				}
			}
		}
		return b.String()
	}

	const unknownCall = `{"name": "python", "arguments": {"script": "ls"}}`
	const unavailable = "I tried to use a tool that is not available (python). Please try again."
	toolCall := func(name, args string) []*pb.ChatDelta {
		return []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: name, Arguments: args}}}}
	}
	// callArguments returns the arguments of the function_call items.
	callArguments := func(r *schema.ORResponseResource) []string {
		var out []string
		for _, item := range r.Output {
			if item.Type == "function_call" {
				out = append(out, item.Arguments)
			}
		}
		return out
	}

	Context("non-stream", func() {
		It("returns a parsed call to a declared tool whose arguments do not fit", func() {
			modelSays(badCall, nil)
			resp := nonStream(&config.ModelConfig{})
			Expect(callArguments(resp)).To(ConsistOf(ContainSubstring(`"command"`)))
		})

		It("returns the autoparser's call whose arguments do not fit, unchanged", func() {
			modelSays("", autoparserCall(`{"command":"ls"}`))
			resp := nonStream(&config.ModelConfig{})
			Expect(callArguments(resp)).To(Equal([]string{`{"command":"ls"}`}))
			Expect(messageText(resp)).To(BeEmpty(), "the call is not rendered as text")
		})

		It("returns arguments that are not JSON as the string they are", func() {
			modelSays("", autoparserCall("ls -la"))
			Expect(callArguments(nonStream(&config.ModelConfig{}))).To(Equal([]string{"ls -la"}))
		})

		It("answers with the model's text for a parsed call to an undeclared tool", func() {
			modelSays(unknownCall, nil)
			resp := nonStream(&config.ModelConfig{})
			Expect(types(resp)).NotTo(ContainElement("function_call"))
			Expect(messageText(resp)).To(ContainSubstring(`"python"`))
		})

		It("says the tool is not available for an autoparser call to an undeclared tool", func() {
			modelSays("", toolCall("python", `{"script":"ls"}`))
			resp := nonStream(&config.ModelConfig{})
			Expect(types(resp)).NotTo(ContainElement("function_call"))
			Expect(messageText(resp)).To(Equal(unavailable))
		})

		It("drops only the undeclared call of a mixed set", func() {
			modelSays("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{
				{Name: "python", Arguments: `{}`},
				{Index: 1, Name: "bash", Arguments: `{"command":"ls"}`},
			}}})
			resp := nonStream(&config.ModelConfig{})
			Expect(callArguments(resp)).To(Equal([]string{`{"command":"ls"}`}))
			Expect(messageText(resp)).To(BeEmpty())
		})

		It("keeps a call that fits", func() {
			modelSays(goodCall, nil)
			Expect(types(nonStream(&config.ModelConfig{}))).To(ContainElement("function_call"))
		})

		It("returns every call with disable_tool_call_validation", func() {
			modelSays(unknownCall, nil)
			cfg := &config.ModelConfig{}
			cfg.FunctionsConfig.DisableToolCallValidation = true
			Expect(types(nonStream(cfg))).To(ContainElement("function_call"))
		})
	})

	Context("stream", func() {
		It("returns a parsed call to a declared tool whose arguments do not fit", func() {
			modelSays(badCall, nil)
			resp, _ := stream(&config.ModelConfig{})
			Expect(callArguments(resp)).To(ConsistOf(ContainSubstring(`"command"`)))
		})

		It("returns the autoparser's call whose arguments do not fit, once", func() {
			modelSays("", autoparserCall(`{"command":"ls"}`))
			resp, text := stream(&config.ModelConfig{})
			Expect(callArguments(resp)).To(Equal([]string{`{"command":"ls"}`}))
			Expect(text).To(BeEmpty(), "the call is not rendered as text")
		})

		It("streams the model's text for a parsed call to an undeclared tool", func() {
			modelSays(unknownCall, nil)
			resp, text := stream(&config.ModelConfig{})
			Expect(types(resp)).NotTo(ContainElement("function_call"))
			Expect(messageText(resp)).To(ContainSubstring(`"python"`))
			Expect(text).To(ContainSubstring(`"python"`), "the text must arrive as output_text deltas too")
		})

		It("streams a sentence for an autoparser call to an undeclared tool", func() {
			modelSays("", toolCall("python", `{"script":"ls"}`))
			resp, text := stream(&config.ModelConfig{})
			Expect(types(resp)).NotTo(ContainElement("function_call"))
			Expect(text).To(Equal(unavailable))
			Expect(messageText(resp)).To(Equal(unavailable))
		})

		It("emits a call that fits", func() {
			modelSays(goodCall, nil)
			resp, _ := stream(&config.ModelConfig{})
			Expect(types(resp)).To(ContainElement("function_call"))
		})

		It("returns every call with disable_tool_call_validation", func() {
			modelSays(unknownCall, nil)
			cfg := &config.ModelConfig{}
			cfg.FunctionsConfig.DisableToolCallValidation = true
			resp, _ := stream(cfg)
			Expect(types(resp)).To(ContainElement("function_call"))
		})
	})
})
