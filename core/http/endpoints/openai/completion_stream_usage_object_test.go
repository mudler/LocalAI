package openai

import (
	"context"
	"encoding/json"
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

// With stream_options.include_usage, streaming /v1/completions ends with a
// usage chunk. Every other chunk of that stream is a "text_completion", so the
// usage chunk must be one too, not a "chat.completion.chunk".
var _ = Describe("streaming /v1/completions usage chunk", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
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
				tokenCallback("hi", backend.TokenUsage{Prompt: 3, Completion: 1})
				return backend.LLMResponse{Response: "hi", Usage: backend.TokenUsage{Prompt: 3, Completion: 1}}, nil
			}, nil
		}
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	It("uses the text_completion object for the usage chunk", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
			},
			Context:       ctx,
			Cancel:        cancel,
			Stream:        true,
			StreamOptions: &schema.StreamOptions{IncludeUsage: true},
		}
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello"}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)).To(Succeed())

		var objects []string
		sawUsage := false
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var chunk map[string]any
			Expect(json.Unmarshal([]byte(data), &chunk)).To(Succeed(), "bad chunk: %s", data)
			objects = append(objects, chunk["object"].(string))
			if _, ok := chunk["usage"]; ok {
				sawUsage = true
			}
		}
		Expect(sawUsage).To(BeTrue(), "no usage chunk in: %s", rec.Body.String())
		Expect(objects).ToNot(BeEmpty())
		for _, o := range objects {
			Expect(o).To(Equal("text_completion"), "stream: %s", rec.Body.String())
		}
	})
})
