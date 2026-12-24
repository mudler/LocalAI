package ollama_test

import (
	"context"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/ollama"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Ollama's `format` asks for a JSON reply ("json") or one that follows a JSON
// schema. Both /api/chat and /api/generate must hand the backend a grammar for
// it, as response_format does on /v1/chat/completions.
var _ = Describe("Ollama format", func() {
	var gotGrammar string
	var called bool
	var gotResponseFormat map[string]any
	var gotFromResponseFormat bool

	BeforeEach(func() {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		gotGrammar, called = "", false
		gotResponseFormat, gotFromResponseFormat = nil, false
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			gotGrammar, called = cfg.Grammar, true
			gotResponseFormat, gotFromResponseFormat = cfg.ResponseFormatMap, cfg.ResponseFormatGrammar
			return func() (backend.LLMResponse, error) {
				return backend.LLMResponse{Response: "{}"}, nil
			}, nil
		}
	})

	call := func(path string, format any) *httptest.ResponseRecorder {
		stream := false
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", path, nil)
		c := echo.New().NewContext(request, recorder)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		evaluator := templates.NewEvaluator(GinkgoT().TempDir())
		var handler echo.HandlerFunc
		if path == "/api/chat" {
			req := &schema.OllamaChatRequest{
				Model:    "test-model",
				Messages: []schema.OllamaMessage{{Role: "user", Content: "Say hi"}},
				Stream:   &stream,
				Format:   format,
				Context:  request.Context(),
			}
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
			handler = ollama.ChatEndpoint(nil, nil, evaluator, config.NewApplicationConfig())
		} else {
			req := &schema.OllamaGenerateRequest{
				Model:  "test-model",
				Prompt: "Say hi",
				Stream: &stream,
				Format: format,
				Ctx:    request.Context(),
			}
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
			handler = ollama.GenerateEndpoint(nil, nil, evaluator, config.NewApplicationConfig())
		}
		Expect(handler(c)).To(Succeed())
		return recorder
	}

	DescribeTable(`constrains the reply to JSON for format "json"`,
		func(path string) {
			Expect(call(path, "json").Code).To(Equal(200))
			Expect(gotGrammar).To(Equal(functions.JSONBNF))
			Expect(gotFromResponseFormat).To(BeTrue())
			Expect(gotResponseFormat).To(Equal(map[string]any{"type": "json_object"}))
		},
		Entry("chat", "/api/chat"),
		Entry("generate", "/api/generate"),
	)

	DescribeTable("constrains the reply to a JSON schema format",
		func(path string) {
			format := map[string]any{
				"type": "object",
				"properties": map[string]any{
					"capital": map[string]any{"type": "string"},
				},
			}
			Expect(call(path, format).Code).To(Equal(200))
			Expect(gotGrammar).To(ContainSubstring("capital"))
			Expect(gotFromResponseFormat).To(BeTrue())
			Expect(gotResponseFormat).To(Equal(map[string]any{
				"type":        "json_schema",
				"json_schema": map[string]any{"schema": format},
			}))
		},
		Entry("chat", "/api/chat"),
		Entry("generate", "/api/generate"),
	)

	DescribeTable("leaves the reply free without a format",
		func(path string) {
			Expect(call(path, nil).Code).To(Equal(200))
			Expect(called).To(BeTrue())
			Expect(gotGrammar).To(BeEmpty())
			Expect(gotFromResponseFormat).To(BeFalse())
		},
		Entry("chat", "/api/chat"),
		Entry("generate", "/api/generate"),
	)

	DescribeTable("rejects a format it cannot honour",
		func(path string) {
			Expect(call(path, "yaml").Code).To(Equal(400))
			Expect(called).To(BeFalse())
		},
		Entry("chat", "/api/chat"),
		Entry("generate", "/api/generate"),
	)
})
