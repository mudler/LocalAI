package openai

import (
	"context"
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

// The grammar of a model config (the `grammar:` YAML field) must reach the
// backend when the request sends none of its own. Chat and completions used
// to overwrite it with the request's empty grammar.
var _ = Describe("model config grammar", func() {
	const cfgGrammar = `root ::= "yes" | "no"`

	var origInference modelInferenceFunc
	var captured string

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
		captured = "unset"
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
			captured = c.Grammar
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback("yes", backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: "yes"}, nil
			}, nil
		}
	})
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	newInput := func() *schema.OpenAIRequest {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		return &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "grammar-model"}},
			Context:           ctx,
			Cancel:            cancel,
		}
	}

	newContext := func(path string, input *schema.OpenAIRequest, cfg *config.ModelConfig) echo.Context {
		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return c
	}

	chat := func(cfg *config.ModelConfig, input *schema.OpenAIRequest) {
		input.Messages = userMessages("Is the sky blue?")
		c := newContext("/v1/chat/completions", input, cfg)
		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())
	}

	completion := func(cfg *config.ModelConfig, input *schema.OpenAIRequest) {
		cfg.PromptStrings = []string{"Is the sky blue?"}
		c := newContext("/v1/completions", input, cfg)
		Expect(CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)).To(Succeed())
	}

	It("keeps the config grammar on /v1/chat/completions", func() {
		cfg := &config.ModelConfig{Name: "grammar-model"}
		cfg.Grammar = cfgGrammar
		chat(cfg, newInput())
		Expect(captured).To(Equal(cfgGrammar))
	})

	It("keeps the config grammar on /v1/completions", func() {
		cfg := &config.ModelConfig{Name: "grammar-model"}
		cfg.Grammar = cfgGrammar
		completion(cfg, newInput())
		Expect(captured).To(Equal(cfgGrammar))
	})

	It("lets response_format replace the config grammar on /v1/completions", func() {
		cfg := &config.ModelConfig{Name: "grammar-model"}
		cfg.Grammar = cfgGrammar
		cfg.ResponseFormatMap = map[string]any{"type": "json_object"}
		completion(cfg, newInput())
		Expect(captured).To(Equal(functions.JSONBNF))
	})

	It("lets response_format replace the config grammar on /v1/chat/completions", func() {
		cfg := &config.ModelConfig{Name: "grammar-model"}
		cfg.Grammar = cfgGrammar
		cfg.ResponseFormatMap = map[string]any{"type": "json_object"}
		chat(cfg, newInput())
		Expect(captured).To(Equal(functions.JSONBNF))
	})
})
