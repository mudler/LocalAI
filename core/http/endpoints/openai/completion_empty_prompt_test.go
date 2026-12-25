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
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A non-streaming /v1/completions request whose prompt does not resolve to
// any string (a token array such as [1,2,3], an empty array or a missing
// prompt) used to skip the generation loop and answer 200 with no choices.
var _ = Describe("non-streaming /v1/completions with no prompt string", func() {
	var (
		origInference modelInferenceFunc
		calls         int
	)

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
		calls = 0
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
				calls++
				return backend.LLMResponse{Response: "answer"}, nil
			}, nil
		}
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	// run drives CompletionEndpoint with the prompt strings the request
	// middleware would have left on the per-request config.
	run := func(prompt any, prompts []string) (*httptest.ResponseRecorder, error) {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
			},
			Prompt:  prompt,
			Context: ctx,
			Cancel:  cancel,
		}
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = prompts

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		err := CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)
		return rec, err
	}

	expectBadRequest := func(rec *httptest.ResponseRecorder, err error) {
		Expect(err).To(HaveOccurred(), "status %d body %s", rec.Code, rec.Body.String())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue(), err.Error())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(httpErr.Message).To(ContainSubstring("prompt is required"))
		Expect(calls).To(Equal(0))
	}

	It("rejects a token array prompt with 400", func() {
		// The middleware drops the non-string items of [1,2,3].
		expectBadRequest(run([]any{float64(1), float64(2), float64(3)}, nil))
	})

	It("rejects an empty prompt array with 400", func() {
		expectBadRequest(run([]any{}, nil))
	})

	It("rejects a missing prompt with 400", func() {
		expectBadRequest(run(nil, nil))
	})

	It("still completes a string prompt", func() {
		rec, err := run("hello", []string{"hello"})
		Expect(err).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"text":"answer"`))
		Expect(calls).To(Equal(1))
	})
})
