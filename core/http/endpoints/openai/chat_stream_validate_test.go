package openai

import (
	"context"
	"strings"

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
// parsing found the call in the text or the C++ autoparser returned it. The
// case that prompted this: a model called a bash tool whose schema has
// "script" with {"command": ...}.
var _ = Describe("streaming tool calls are validated", func() {
	var origInference modelInferenceFunc
	appCfg := config.NewApplicationConfig()

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	// streamWith makes the stub backend stream text through the token
	// callback and return deltas as the C++ autoparser's ChatDeltas. With no
	// deltas it is a backend whose parser found no tool call.
	streamWith := func(text string, deltas []*pb.ChatDelta) {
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
	streamText := func(text string) { streamWith(text, nil) }

	bashReq := func() *schema.OpenAIRequest {
		ctx, cancel := context.WithCancel(context.Background())
		req := &schema.OpenAIRequest{Context: ctx, Cancel: cancel}
		req.Model = "test-model"
		req.Tools = functions.Tools{{Type: "function", Function: functions.Function{
			Name: "bash",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"script": map[string]any{"type": "string"}},
				"required":   []any{"script"},
			},
		}}}
		return req
	}

	// namedCalls lists the names of the calls the stream opened: a call is
	// sent as a chunk with its name, then chunks with its arguments.
	namedCalls := func(calls []schema.ToolCall) []string {
		var names []string
		for _, c := range calls {
			if c.FunctionCall.Name != "" {
				names = append(names, c.FunctionCall.Name)
			}
		}
		return names
	}
	joinedArgs := func(calls []schema.ToolCall) string {
		var b strings.Builder
		for _, c := range calls {
			b.WriteString(c.FunctionCall.Arguments)
		}
		return b.String()
	}

	run := func(cfg *config.ModelConfig) (toolCalls []schema.ToolCall, content string) {
		responses := make(chan schema.OpenAIResponse)
		collected := make(chan []schema.OpenAIResponse)
		go func() {
			var all []schema.OpenAIResponse
			for r := range responses {
				all = append(all, r)
			}
			collected <- all
		}()
		var text string
		_, err := processStreamWithTools("answer", false, "prompt", bashReq(), cfg, nil, appCfg, nil, responses, "req-1", 0, &text, nil)
		Expect(err).ToNot(HaveOccurred())
		var b strings.Builder
		for _, r := range <-collected {
			for _, ch := range r.Choices {
				if ch.Delta == nil {
					continue
				}
				toolCalls = append(toolCalls, ch.Delta.ToolCalls...)
				if s, ok := ch.Delta.Content.(*string); ok && s != nil {
					b.WriteString(*s)
				}
			}
		}
		return toolCalls, b.String()
	}

	It("emits a call with an argument the schema does not list, once", func() {
		streamText(`{"name": "bash", "arguments": {"command": "ls"}}`)
		calls, _ := run(&config.ModelConfig{})
		Expect(calls).ToNot(BeEmpty())
		Expect(namedCalls(calls)).To(Equal([]string{"bash"}), "the call is not emitted twice")
		Expect(joinedArgs(calls)).To(ContainSubstring(`"command"`), "arguments are unchanged")
	})

	It("answers with a sentence for a call to an undeclared tool parsed from text", func() {
		streamText(`{"name": "python", "arguments": {"script": "ls"}}`)
		calls, content := run(&config.ModelConfig{})
		Expect(calls).To(BeEmpty())
		Expect(content).ToNot(BeEmpty(), "the reply is not empty")
	})

	It("emits a call that fits the schema", func() {
		streamText(`{"name": "bash", "arguments": {"script": "ls"}}`)
		calls, _ := run(&config.ModelConfig{})
		Expect(calls).ToNot(BeEmpty())
		var args strings.Builder
		for _, c := range calls {
			args.WriteString(c.FunctionCall.Arguments)
		}
		Expect(args.String()).To(ContainSubstring(`"script"`))
	})

	It("keeps the old behavior with disable_tool_call_validation", func() {
		streamText(`{"name": "bash", "arguments": {"command": "ls"}}`)
		cfg := &config.ModelConfig{}
		cfg.FunctionsConfig.DisableToolCallValidation = true
		calls, _ := run(cfg)
		Expect(calls).ToNot(BeEmpty())
	})

	It("emits an autoparser call with an argument the schema does not list", func() {
		streamWith("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: `{"command":"ls"}`}}}})
		calls, content := run(&config.ModelConfig{})
		Expect(namedCalls(calls)).To(Equal([]string{"bash"}))
		Expect(joinedArgs(calls)).To(Equal(`{"command":"ls"}`))
		Expect(content).To(BeEmpty(), "the call is not rendered as text")
	})

	It("emits an autoparser call whose arguments are not JSON as they are", func() {
		streamWith("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: `ls -la`}}}})
		calls, _ := run(&config.ModelConfig{})
		Expect(namedCalls(calls)).To(Equal([]string{"bash"}))
		Expect(joinedArgs(calls)).To(Equal(`ls -la`))
	})

	It("says the tool is not available for an autoparser call to an undeclared tool", func() {
		streamWith("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "python", Arguments: `{"script":"ls"}`}}}})
		calls, content := run(&config.ModelConfig{})
		Expect(calls).To(BeEmpty())
		Expect(content).To(Equal("I tried to use a tool that is not available (python). Please try again."))
	})

	It("drops only the undeclared call of a mixed set", func() {
		streamWith("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{
			{Name: "python", Arguments: `{}`},
			{Index: 1, Name: "bash", Arguments: `{"command":"ls"}`},
		}}})
		calls, content := run(&config.ModelConfig{})
		Expect(namedCalls(calls)).To(Equal([]string{"bash"}))
		Expect(content).To(BeEmpty())
	})

	It("emits an autoparser call that fits", func() {
		streamWith("", []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: `{"script":"ls"}`}}}})
		calls, _ := run(&config.ModelConfig{})
		Expect(calls).ToNot(BeEmpty())
	})

	It("does not validate when LocalAI's own grammar constrained the output", func() {
		streamText(`{"name": "bash", "arguments": {"command": "ls"}}`)
		cfg := &config.ModelConfig{}
		cfg.Grammar = "root ::= ..."
		calls, _ := run(cfg)
		Expect(calls).ToNot(BeEmpty())
	})
})
