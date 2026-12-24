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

// A backend failure on streaming /v1/completions used to be sent as a normal
// completion chunk whose text was "Internal error: ..." with finish_reason
// "stop", so clients showed the error as generated text. It now follows
// /v1/chat/completions: an HTTP error before the first chunk, an OpenAI error
// object and [DONE] after it.
var _ = Describe("streaming /v1/completions backend errors", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	stubFailingBackend := func(tokens ...string) {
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
				for _, t := range tokens {
					tokenCallback(t, backend.TokenUsage{})
				}
				return backend.LLMResponse{}, errors.New("backend crashed")
			}, nil
		}
	}

	run := func() (*httptest.ResponseRecorder, error) {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
			},
			Context: ctx,
			Cancel:  cancel,
			Stream:  true,
		}
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello"}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		err := CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)
		return rec, err
	}

	It("ends a partly sent stream with an error object and [DONE]", func() {
		stubFailingBackend("partial")

		rec, err := run()
		Expect(err).ToNot(HaveOccurred())

		body := rec.Body.String()
		Expect(body).To(ContainSubstring(`"text":"partial"`))
		Expect(body).ToNot(ContainSubstring("Internal error: backend crashed"))
		Expect(body).To(ContainSubstring(`data: {"error":{"code":"server_error","message":"backend crashed","type":"server_error"}}`))
		Expect(strings.TrimSpace(body)).To(HaveSuffix("data: [DONE]"))
	})

	It("answers with an HTTP error when nothing was streamed yet", func() {
		stubFailingBackend()

		rec, err := run()
		Expect(err).To(MatchError(ContainSubstring("backend crashed")))
		Expect(rec.Body.String()).To(BeEmpty())
		Expect(rec.Header().Get("Content-Type")).ToNot(Equal("text/event-stream"))
	})
})
