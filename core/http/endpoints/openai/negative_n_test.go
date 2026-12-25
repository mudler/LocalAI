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

// n is optional (0 means one choice), but a negative n used to skip the
// generation loop and answer 200 with an empty "choices" array.
var _ = Describe("negative n on text endpoints", func() {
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

	call := func(path string, n int, cfg *config.ModelConfig, messages []schema.Message, h echo.HandlerFunc) (*httptest.ResponseRecorder, error) {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
				N:                 n,
			},
			Messages: messages,
			Context:  ctx,
			Cancel:   cancel,
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		err := h(c)
		return rec, err
	}

	expectBadRequest := func(rec *httptest.ResponseRecorder, err error) {
		Expect(err).To(HaveOccurred(), "status %d body %s", rec.Code, rec.Body.String())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue(), err.Error())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(calls).To(Equal(0))
	}

	It("rejects a negative n on /v1/completions", func() {
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello"}
		expectBadRequest(call("/v1/completions", -1, cfg, nil,
			CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())))
	})

	It("rejects a negative n on /v1/edits", func() {
		cfg := &config.ModelConfig{}
		cfg.InputStrings = []string{"hello"}
		expectBadRequest(call("/v1/edits", -1, cfg, nil,
			EditEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())))
	})

	It("rejects a negative n on /v1/chat/completions", func() {
		cfg := &config.ModelConfig{Name: "test-model"}
		expectBadRequest(call("/v1/chat/completions", -2, cfg, userMessages("hi"),
			ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)))
	})

	It("still answers one choice when n is omitted", func() {
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello"}
		rec, err := call("/v1/completions", 0, cfg, nil,
			CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig()))
		Expect(err).ToNot(HaveOccurred())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(calls).To(Equal(1))
	})
})
