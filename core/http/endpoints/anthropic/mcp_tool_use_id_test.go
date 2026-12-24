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

// idMCP serves one MCP tool, "lookup", that LocalAI runs itself.
type idMCP struct{}

func (idMCP) DiscoverTools(context.Context) ([]functions.Function, error) { return nil, nil }
func (idMCP) IsTool(name string) bool                                     { return name == "lookup" }
func (idMCP) HasTools() bool                                              { return true }
func (idMCP) ExecuteTool(context.Context, string, string) (string, error) { return "42", nil }

// All MCP rounds of a streamed request go out as one message, so the
// tool_use ids made up for calls parsed from the text must not repeat
// from one round to the next.
var _ = Describe("Anthropic stream tool_use ids with MCP tools", func() {
	origInference := backend.ModelInferenceFunc
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	It("gives each tool_use block of the message its own id", func() {
		replies := []string{
			`{"name": "lookup", "arguments": {"q": "answer"}}`,
			`{"name": "read", "arguments": {"path": "notes.txt"}}`,
		}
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

		obj := func(prop string) map[string]any {
			return map[string]any{"type": "object", "properties": map[string]any{prop: map[string]any{"type": "string"}}}
		}
		funcs := functions.Functions{{Name: "lookup", Parameters: obj("q")}, {Name: "read", Parameters: obj("path")}}
		input := &schema.AnthropicRequest{Model: "test-model", MaxTokens: 100, Stream: true}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		openAIReq := &schema.OpenAIRequest{Context: ctx, Cancel: cancel}
		openAIReq.Model = input.Model

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/messages", nil), rec)
		err := handleAnthropicStream(c, "id1", input, &config.ModelConfig{}, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, funcs, true, idMCP{}, templates.NewEvaluator(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		Expect(round).To(Equal(2))

		var ids []string
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			var e schema.AnthropicStreamEvent
			Expect(json.Unmarshal([]byte(data), &e)).To(Succeed())
			if e.Type == "content_block_start" && e.ContentBlock != nil && e.ContentBlock.Type == "tool_use" {
				ids = append(ids, e.ContentBlock.ID)
			}
		}
		Expect(ids).To(HaveLen(2))
		Expect(ids[0]).ToNot(Equal(ids[1]), "tool_use ids: %v", ids)

		// The tool result of the MCP round answers the call the client saw.
		history := openAIReq.Messages
		Expect(history).ToNot(BeEmpty())
		var resultIDs []string
		for _, m := range history {
			if m.Role == "tool" {
				resultIDs = append(resultIDs, m.ToolCallID)
			}
		}
		Expect(resultIDs).To(Equal(ids[:1]))
	})
})
