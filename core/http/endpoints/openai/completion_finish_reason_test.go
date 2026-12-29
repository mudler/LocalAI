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

// Chat already reports finish_reason "length" when generation hits max_tokens
// (issue #9716). /v1/completions always returned "stop", so a client could not
// tell a natural end from a truncated completion.
var _ = Describe("/v1/completions finish_reason", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	stubBackend := func(usage backend.TokenUsage, response string) {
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
					tokenCallback(response, usage)
				}
				return backend.LLMResponse{Response: response, Usage: usage}, nil
			}, nil
		}
	}

	serve := func(stream bool, maxTokens *int, prompts ...string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
			},
			Context: ctx,
			Cancel:  cancel,
			Stream:  stream,
		}
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = append([]string{"hello"}, prompts...)
		cfg.Maxtokens = maxTokens

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig())(c)).To(Succeed())
		return rec
	}

	It("reports length when a non-streaming completion reaches max_tokens", func() {
		maxTokens := 4
		stubBackend(backend.TokenUsage{Prompt: 3, Completion: 4}, "abcd")

		rec := serve(false, &maxTokens)

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed(), rec.Body.String())
		Expect(resp.Choices).ToNot(BeEmpty())
		Expect(resp.Choices[0].FinishReason).ToNot(BeNil())
		Expect(*resp.Choices[0].FinishReason).To(Equal(FinishReasonLength))
	})

	It("still reports stop when a non-streaming completion ends below max_tokens", func() {
		maxTokens := 4
		stubBackend(backend.TokenUsage{Prompt: 3, Completion: 2}, "ab")

		rec := serve(false, &maxTokens)

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed(), rec.Body.String())
		Expect(resp.Choices).ToNot(BeEmpty())
		Expect(resp.Choices[0].FinishReason).ToNot(BeNil())
		Expect(*resp.Choices[0].FinishReason).To(Equal(FinishReasonStop))
	})

	It("reports length only for the prompt whose completion reached max_tokens", func() {
		maxTokens := 4
		counts := []int{4, 2}
		call := 0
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
				usage := backend.TokenUsage{Prompt: 3, Completion: counts[call]}
				call++
				return backend.LLMResponse{Response: "ab", Usage: usage}, nil
			}, nil
		}

		rec := serve(false, &maxTokens, "bye")

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed(), rec.Body.String())
		Expect(resp.Choices).To(HaveLen(2))
		Expect(*resp.Choices[0].FinishReason).To(Equal(FinishReasonLength))
		Expect(*resp.Choices[1].FinishReason).To(Equal(FinishReasonStop))
	})

	It("reports length on the final streaming chunk when max_tokens is reached", func() {
		maxTokens := 4
		stubBackend(backend.TokenUsage{Prompt: 3, Completion: 4}, "abcd")

		rec := serve(true, &maxTokens)

		var lastFinish string
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") || strings.Contains(line, "[DONE]") {
				continue
			}
			var chunk schema.OpenAIResponse
			Expect(json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk)).To(Succeed(), line)
			if len(chunk.Choices) > 0 && chunk.Choices[0].FinishReason != nil {
				lastFinish = *chunk.Choices[0].FinishReason
			}
		}
		Expect(lastFinish).To(Equal(FinishReasonLength))
	})
})
