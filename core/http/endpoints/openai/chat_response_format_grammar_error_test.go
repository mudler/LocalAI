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

// Issue #13309: when no grammar can be built from a json_schema
// response_format, the request used to run without a grammar and the model
// answered with free text. It now fails with 400 before the model runs.
var _ = Describe("ChatEndpoint response_format json_schema without a grammar", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	run := func(jsonSchema map[string]any) (error, bool) {
		called := false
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
			reply := `not json`
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(reply, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: reply}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{
			Name:    "schema-test",
			Backend: "llama-cpp",
			ResponseFormatMap: map[string]any{
				"type":        "json_schema",
				"json_schema": map[string]any{"name": "thing", "strict": true, "schema": jsonSchema},
			},
		}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "schema-test"}},
			Messages:          userMessages("Return a thing"),
			Context:           ctx,
			Cancel:            cancel,
		}

		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		err := ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)
		return err, called
	}

	It("answers 400 and does not run the model when the schema names a missing definition", func() {
		err, called := run(map[string]any{
			"type":       "object",
			"properties": map[string]any{"item": map[string]any{"$ref": "#/$defs/missing"}},
		})
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue(), "error: %v", err)
		Expect(he.Code).To(Equal(http.StatusBadRequest))
		Expect(he.Message).To(ContainSubstring("json_schema"))
		Expect(called).To(BeFalse())
	})

	It("still runs the model for a schema it can build", func() {
		err, called := run(map[string]any{
			"type":       "object",
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeTrue())
	})
})
