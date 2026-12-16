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

// Issue #11709: a strict tool used to force LocalAI's own tool grammar even
// when the model config sets no_grammar. With the Jinja template pipeline the
// llama-cpp backend then dropped the tools from the template, so the model
// never saw them and tool calling failed.
var _ = Describe("ChatEndpoint strict tools and no_grammar", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	grammarFor := func(noGrammar bool) string {
		var captured string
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
			reply := `{"name":"lookup","arguments":{"q":"x"}}`
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(reply, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: reply}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{Name: "strict-tools", Backend: "llama-cpp"}
		cfg.FunctionsConfig.GrammarConfig.NoGrammar = noGrammar
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "strict-tools"}},
			Messages:          userMessages("Call lookup"),
			Functions: []functions.Function{{
				Name:       "lookup",
				Strict:     true,
				Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
			}},
			Context: ctx,
			Cancel:  cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())
		return captured
	}

	It("does not generate a tool grammar when no_grammar is set", func() {
		Expect(grammarFor(true)).To(BeEmpty())
	})

	It("still generates a tool grammar when grammars are enabled", func() {
		Expect(grammarFor(false)).NotTo(BeEmpty())
	})
})
