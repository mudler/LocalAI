package ollama_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/ollama"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Ollama /api/chat tools", func() {
	var (
		gotToolsJSON          string
		gotMessages           schema.Messages
		gotResponseFormatGram bool
		mockResp              backend.LLMResponse
		streamTokens          []string
	)

	BeforeEach(func() {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		gotToolsJSON = ""
		gotMessages = nil
		gotResponseFormatGram = false
		mockResp = backend.LLMResponse{Response: "ok"}
		streamTokens = nil

		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			gotToolsJSON = tools
			gotMessages = messages
			gotResponseFormatGram = cfg.ResponseFormatGrammar
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					for _, tok := range streamTokens {
						tokenCallback(tok, mockResp.Usage)
					}
				}
				return mockResp, nil
			}, nil
		}
	})

	pingTool := []any{
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "ping",
				"description": "Test function",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"host": map[string]any{"type": "string"}},
				},
			},
		},
	}

	doChat := func(req *schema.OllamaChatRequest, cfg *config.ModelConfig) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		httpReq := httptest.NewRequest("POST", "/api/chat", nil)
		req.Context = httpReq.Context()
		c := echo.New().NewContext(httpReq, recorder)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
		evaluator := templates.NewEvaluator(GinkgoT().TempDir())
		handler := ollama.ChatEndpoint(nil, nil, evaluator, config.NewApplicationConfig())
		Expect(handler(c)).To(Succeed())
		return recorder
	}

	It("forwards tools to the backend and returns ChatDeltas tool_calls in Ollama format (non-streaming)", func() {
		stream := false
		mockResp = backend.LLMResponse{
			Response: "",
			ChatDeltas: []*pb.ChatDelta{
				{
					ToolCalls: []*pb.ToolCallDelta{
						{Index: 0, Id: "call_1", Name: "ping", Arguments: `{"host":"localhost"}`},
					},
				},
			},
		}

		rec := doChat(&schema.OllamaChatRequest{
			Model:    "test-model",
			Stream:   &stream,
			Messages: []schema.OllamaMessage{{Role: "user", Content: "Call ping"}},
			Tools:    pingTool,
		}, &config.ModelConfig{})

		Expect(rec.Code).To(Equal(200))
		Expect(gotToolsJSON).To(ContainSubstring(`"name":"ping"`))

		var resp schema.OllamaChatResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Done).To(BeTrue())
		Expect(resp.Message.ToolCalls).To(HaveLen(1))
		tc := resp.Message.ToolCalls[0].(map[string]any)
		fn := tc["function"].(map[string]any)
		Expect(fn["name"]).To(Equal("ping"))
		Expect(fn["arguments"]).To(Equal(map[string]any{"host": "localhost"}))
	})

	It("falls back to text function-call parsing when ChatDeltas are absent (non-streaming)", func() {
		stream := false
		mockResp = backend.LLMResponse{
			Response: `{"name":"ping","arguments":{"host":"127.0.0.1"}}`,
		}

		rec := doChat(&schema.OllamaChatRequest{
			Model:    "test-model",
			Stream:   &stream,
			Messages: []schema.OllamaMessage{{Role: "user", Content: "Call ping"}},
			Tools:    pingTool,
		}, &config.ModelConfig{})

		Expect(rec.Code).To(Equal(200))
		var resp schema.OllamaChatResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Message.Content).To(BeEmpty())
		Expect(resp.Message.ToolCalls).To(HaveLen(1))
		fn := resp.Message.ToolCalls[0].(map[string]any)["function"].(map[string]any)
		Expect(fn["name"]).To(Equal("ping"))
		Expect(fn["arguments"]).To(Equal(map[string]any{"host": "127.0.0.1"}))
	})

	It("emits tool_calls in NDJSON stream before the final done chunk", func() {
		stream := true
		mockResp = backend.LLMResponse{
			ChatDeltas: []*pb.ChatDelta{
				{
					ToolCalls: []*pb.ToolCallDelta{
						{Index: 0, Id: "call_2", Name: "ping", Arguments: `{"host":"example.com"}`},
					},
				},
			},
		}

		rec := doChat(&schema.OllamaChatRequest{
			Model:    "test-model",
			Stream:   &stream,
			Messages: []schema.OllamaMessage{{Role: "user", Content: "Call ping"}},
			Tools:    pingTool,
		}, &config.ModelConfig{})

		Expect(rec.Code).To(Equal(200))
		Expect(gotToolsJSON).To(ContainSubstring(`"name":"ping"`))

		var chunks []schema.OllamaChatResponse
		scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
		for scanner.Scan() {
			var ch schema.OllamaChatResponse
			Expect(json.Unmarshal(scanner.Bytes(), &ch)).To(Succeed())
			chunks = append(chunks, ch)
		}
		Expect(chunks).To(HaveLen(2))
		Expect(chunks[0].Done).To(BeFalse())
		Expect(chunks[0].Message.ToolCalls).To(HaveLen(1))
		fn := chunks[0].Message.ToolCalls[0].(map[string]any)["function"].(map[string]any)
		Expect(fn["name"]).To(Equal("ping"))
		Expect(fn["arguments"]).To(Equal(map[string]any{"host": "example.com"}))
		Expect(chunks[1].Done).To(BeTrue())
	})

	It("preserves assistant tool_calls and tool-result messages across turns", func() {
		stream := false
		rec := doChat(&schema.OllamaChatRequest{
			Model:  "test-model",
			Stream: &stream,
			Messages: []schema.OllamaMessage{
				{Role: "user", Content: "Ping localhost"},
				{
					Role: "assistant",
					ToolCalls: []any{
						map[string]any{
							"id": "call_1",
							"function": map[string]any{
								"index":     0,
								"name":      "ping",
								"arguments": map[string]any{"host": "localhost"},
							},
						},
					},
				},
				{Role: "tool", ToolName: "ping", ToolCallID: "call_1", Content: `{"ok":true}`},
			},
			Tools:  pingTool,
			Format: "json",
		}, &config.ModelConfig{})

		Expect(rec.Code).To(Equal(200))
		Expect(gotResponseFormatGram).To(BeFalse())
		Expect(gotMessages).To(HaveLen(3))
		Expect(gotMessages[1].ToolCalls).To(HaveLen(1))
		Expect(gotMessages[1].ToolCalls[0].ID).To(Equal("call_1"))
		Expect(gotMessages[1].ToolCalls[0].FunctionCall.Name).To(Equal("ping"))
		Expect(gotMessages[1].ToolCalls[0].FunctionCall.Arguments).To(MatchJSON(`{"host":"localhost"}`))
		Expect(gotMessages[2].Role).To(Equal("tool"))
		Expect(gotMessages[2].Name).To(Equal("ping"))
		Expect(gotMessages[2].ToolCallID).To(Equal("call_1"))
	})
})
