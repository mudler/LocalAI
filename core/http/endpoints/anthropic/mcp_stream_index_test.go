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
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeMCP serves one MCP tool, "lookup", that LocalAI runs itself.
type fakeMCP struct{ calls int }

func (f *fakeMCP) DiscoverTools(context.Context) ([]functions.Function, error) { return nil, nil }
func (f *fakeMCP) IsTool(name string) bool                                     { return name == "lookup" }
func (f *fakeMCP) HasTools() bool                                              { return true }
func (f *fakeMCP) ExecuteTool(context.Context, string, string) (string, error) {
	f.calls++
	return "42", nil
}

// A streamed message that runs an MCP tool spans several inference rounds,
// but it is still one message: its content blocks are numbered 0, 1, 2, ...
// across all rounds, each index started once.
var _ = Describe("Anthropic stream with MCP tools", func() {
	origInference := backend.ModelInferenceFunc
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	It("numbers the content blocks across MCP rounds", func() {
		replies := []string{`{"name": "lookup", "arguments": {"q": "answer"}}`, "The answer is 42."}
		round := 0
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
			text := replies[round]
			round++
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(text, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: text}, nil
			}, nil
		}

		funcs := functions.Functions{{Name: "lookup", Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"q": map[string]any{"type": "string"}},
		}}}
		input := &schema.AnthropicRequest{Model: "test-model", MaxTokens: 100, Stream: true}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		openAIReq := &schema.OpenAIRequest{Context: ctx, Cancel: cancel}
		openAIReq.Model = input.Model
		exec := &fakeMCP{}

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/messages", nil), rec)
		err := handleAnthropicStream(c, "id1", input, &config.ModelConfig{}, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, funcs, true, exec, templates.NewEvaluator(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		Expect(exec.calls).To(Equal(1))

		events := mcpStreamEvents(rec.Body.String())
		var started []int
		for _, e := range events {
			if e.Type == "content_block_start" {
				started = append(started, *e.Index)
			}
		}
		for i, idx := range started {
			Expect(idx).To(Equal(i), "content_block_start indexes: %v", started)
		}
		Expect(rec.Body.String()).To(ContainSubstring("The answer is 42."))
		Expect(strings.Count(rec.Body.String(), "event: message_start")).To(Equal(1))
	})
})

func mcpStreamEvents(body string) []schema.AnthropicStreamEvent {
	var events []schema.AnthropicStreamEvent
	for _, line := range strings.Split(body, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e schema.AnthropicStreamEvent
		Expect(json.Unmarshal([]byte(data), &e)).To(Succeed())
		events = append(events, e)
	}
	return events
}
