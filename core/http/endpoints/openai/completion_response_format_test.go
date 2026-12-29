package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CompletionEndpoint response_format json_schema", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	run := func(jsonSchema map[string]any) (error, string, bool) {
		called := false
		grammar := ""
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
			called = true
			grammar = c.Grammar
			return func() (backend.LLMResponse, error) {
				return backend.LLMResponse{Response: `{"name":"hammer"}`}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{
			Name:          "schema-test",
			Backend:       "llama-cpp",
			PromptStrings: []string{"Return a thing"},
			ResponseFormatMap: map[string]any{
				"type":        "json_schema",
				"json_schema": map[string]any{"name": "thing", "strict": true, "schema": jsonSchema},
			},
		}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "schema-test"}},
			Prompt:            "Return a thing",
			Context:           ctx,
			Cancel:            cancel,
		}

		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		err := CompletionEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())(c)
		return err, grammar, called
	}

	It("constrains the output with a grammar built from the schema", func() {
		err, grammar, called := run(map[string]any{
			"type":       "object",
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeTrue())
		Expect(grammar).To(ContainSubstring(`name`))
	})

	It("answers 400 and does not run the model when no grammar can be built", func() {
		err, _, called := run(map[string]any{
			"type":       "object",
			"properties": map[string]any{"item": map[string]any{"$ref": "#/$defs/missing"}},
		})
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue(), "error: %v", err)
		Expect(he.Code).To(Equal(http.StatusBadRequest))
		Expect(called).To(BeFalse())
	})
})
