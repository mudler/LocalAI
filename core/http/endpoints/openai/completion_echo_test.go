package openai

import (
	"context"
	"encoding/json"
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

// /v1/completions with echo=true returns the prompt in front of the
// generated text, as OpenAI's legacy completions API does.
var _ = Describe("/v1/completions echo", func() {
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
				if tokenCallback != nil {
					tokenCallback(" world", backend.TokenUsage{Prompt: 1, Completion: 1})
				}
				return backend.LLMResponse{Response: " world", Usage: backend.TokenUsage{Prompt: 1, Completion: 1}}, nil
			}, nil
		}
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	serve := func(stream, echoPrompt bool, prompts ...string) (*httptest.ResponseRecorder, error) {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
				Echo:              echoPrompt,
			},
			Context: ctx,
			Cancel:  cancel,
			Stream:  stream,
		}
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = prompts
		// The request middleware copies echo into the model config.
		cfg.Echo = echoPrompt

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		err := CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)
		return rec, err
	}

	run := func(stream, echoPrompt bool, prompts ...string) *httptest.ResponseRecorder {
		rec, err := serve(stream, echoPrompt, prompts...)
		Expect(err).NotTo(HaveOccurred())
		return rec
	}

	texts := func(body []byte) []string {
		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(body, &resp)).To(Succeed())
		out := []string{}
		for _, ch := range resp.Choices {
			out = append(out, ch.Text)
		}
		return out
	}

	It("prepends each prompt to its choice", func() {
		rec := run(false, true, "hello", "bye")
		Expect(texts(rec.Body.Bytes())).To(Equal([]string{"hello world", "bye world"}))
	})

	It("leaves the text alone without echo", func() {
		rec := run(false, false, "hello")
		Expect(texts(rec.Body.Bytes())).To(Equal([]string{" world"}))
	})

	It("answers a backend error before the first token with an HTTP status", func() {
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
			return nil, errors.New("no backend")
		}
		rec, err := serve(true, true, "hello")
		Expect(err).To(HaveOccurred())
		Expect(rec.Body.String()).NotTo(ContainSubstring("hello"))
	})

	It("streams the prompt before the generated text", func() {
		rec := run(true, true, "hello")
		var sb strings.Builder
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var chunk schema.OpenAIResponse
			Expect(json.Unmarshal([]byte(data), &chunk)).To(Succeed(), "bad chunk: %s", data)
			for _, ch := range chunk.Choices {
				sb.WriteString(ch.Text)
			}
		}
		Expect(sb.String()).To(Equal("hello world"), "stream: %s", rec.Body.String())
	})
})
