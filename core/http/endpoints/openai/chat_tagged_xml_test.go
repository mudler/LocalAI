package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A model that writes its calls as plain text in the tagged-xml format
// (MiniCPM-o 5.5): the backend returns only text, and the endpoint finds the
// calls. The specs run the real ChatEndpoint against a stub backend.
var _ = Describe("ChatEndpoint with the tagged-xml tool format", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	const call = "<tool_call>\n<function=get_weather>\n<parameter=city>\nRome\n</parameter>\n<parameter=days>\n3\n</parameter>\n</function>\n</tool_call>"

	// stub streams the answer in the given pieces.
	stub := func(pieces ...string) {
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
					for _, p := range pieces {
						tokenCallback(p, backend.TokenUsage{})
					}
				}
				return backend.LLMResponse{Response: strings.Join(pieces, "")}, nil
			}, nil
		}
	}

	weather := functions.Function{
		Name: "get_weather",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{"type": "string"},
				"days": map[string]any{"type": "integer"},
			},
			"required": []any{"city"},
		},
	}

	do := func(stream bool) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		cfg := &config.ModelConfig{
			Name:            "minicpm-tools",
			Backend:         "minicpm-test",
			FunctionsConfig: functions.FunctionsConfig{XMLFormatPreset: functions.TaggedXMLFormat},
		}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "minicpm-tools"}},
			Messages:          userMessages("Weather in Rome?"),
			Stream:            stream,
			Context:           ctx,
			Cancel:            cancel,
			Functions:         functions.Functions{weather},
			Tools:             functions.Tools{{Type: "function", Function: weather}},
		}
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())
		return rec
	}

	It("returns the calls and the text around them in a non-streamed reply", func() {
		stub("Let me check.\n\n" + call + "\n" + strings.ReplaceAll(call, "Rome", "Paris"))
		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(do(false).Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Choices).To(HaveLen(1))
		msg := resp.Choices[0].Message
		Expect(msg.ToolCalls).To(HaveLen(2))
		Expect(msg.ToolCalls[0].FunctionCall.Name).To(Equal("get_weather"))
		Expect(msg.ToolCalls[0].FunctionCall.Arguments).To(MatchJSON(`{"city":"Rome","days":3}`))
		Expect(msg.ToolCalls[1].FunctionCall.Arguments).To(MatchJSON(`{"city":"Paris","days":3}`))
		Expect(msg.Content).To(Equal("Let me check."))
		Expect(*resp.Choices[0].FinishReason).To(Equal("tool_calls"))
	})

	It("answers in plain content when the model does not call a tool", func() {
		stub("It is sunny in Rome. Use a <b>.")
		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(do(false).Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Choices[0].Message.ToolCalls).To(BeEmpty())
		Expect(resp.Choices[0].Message.Content).To(Equal("It is sunny in Rome. Use a <b>."))
	})

	// sse reads the chunks of a streamed reply.
	sse := func(rec *httptest.ResponseRecorder) (content string, calls []schema.ToolCall) {
		var b strings.Builder
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var r schema.OpenAIResponse
			if json.Unmarshal([]byte(data), &r) != nil {
				continue
			}
			for _, ch := range r.Choices {
				if ch.Delta == nil {
					continue
				}
				calls = append(calls, ch.Delta.ToolCalls...)
				if s, ok := ch.Delta.Content.(*string); ok && s != nil {
					b.WriteString(*s)
				}
				if s, ok := ch.Delta.Content.(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String(), calls
	}

	// Every way to cut the answer into two tokens, and a token per byte.
	It("never streams half a tag as content, however the tokens are cut", func() {
		answer := "Let me check.\n\n" + call
		cuts := [][]string{}
		for i := 1; i < len(answer); i++ {
			cuts = append(cuts, []string{answer[:i], answer[i:]})
		}
		bytewise := make([]string, 0, len(answer))
		for i := 0; i < len(answer); i++ {
			bytewise = append(bytewise, answer[i:i+1])
		}
		cuts = append(cuts, bytewise)
		for _, pieces := range cuts {
			stub(pieces...)
			content, calls := sse(do(true))
			Expect(content).To(Equal("Let me check.\n\n"), "pieces %q", pieces[:min(len(pieces), 2)])
			var names []string
			var args strings.Builder
			for _, c := range calls {
				if c.FunctionCall.Name != "" {
					names = append(names, c.FunctionCall.Name)
				}
				args.WriteString(c.FunctionCall.Arguments)
			}
			Expect(names).To(Equal([]string{"get_weather"}))
			Expect(args.String()).To(MatchJSON(`{"city":"Rome","days":3}`))
		}
	})

	It("streams an answer that only looks like the start of a tag", func() {
		stub("Use the ", "<tool", "box> to ", "open <", "function", " calls.")
		content, calls := sse(do(true))
		Expect(calls).To(BeEmpty())
		Expect(content).To(Equal("Use the <toolbox> to open <function calls."))
	})

	It("sends held text when the answer ends on a possible tag", func() {
		stub("Result is a ", "<tool_c")
		content, calls := sse(do(true))
		Expect(calls).To(BeEmpty())
		Expect(content).To(Equal("Result is a <tool_c"))
	})

	It("sends no call for an answer cut off inside a call", func() {
		stub("Checking.\n<tool_call>\n<function=get_weather>\n<parameter=city>\nRo")
		content, calls := sse(do(true))
		for _, c := range calls {
			Expect(c.FunctionCall.Arguments).To(BeEmpty())
		}
		Expect(content).To(Equal("Checking.\n"))
	})
})
