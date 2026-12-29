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
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// With n > 1 the usage adds up the completion tokens of every choice, so the
// max_tokens check must look at each completion on its own: two answers of 60
// tokens under max_tokens 100 both stopped naturally.
var _ = Describe("ChatEndpoint finish_reason with n > 1", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	serve := func(completionTokens []int, maxTokens int, funcs ...functions.Function) schema.OpenAIResponse {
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
				usage := backend.TokenUsage{Prompt: 5, Completion: completionTokens[call]}
				call++
				return backend.LLMResponse{Response: "an answer", Usage: usage}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{Name: "n-test", Backend: "llama-cpp"}
		cfg.Maxtokens = &maxTokens
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "n-test"},
				N:                 len(completionTokens),
			},
			Messages:  userMessages("hi"),
			Functions: funcs,
			Context:   ctx,
			Cancel:    cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		if len(funcs) == 0 {
			Expect(resp.Choices).To(HaveLen(len(completionTokens)))
		}
		return resp
	}

	finishReasons := func(resp schema.OpenAIResponse) []string {
		var out []string
		for _, ch := range resp.Choices {
			Expect(ch.FinishReason).NotTo(BeNil())
			out = append(out, *ch.FinishReason)
		}
		return out
	}

	It("reports stop for every choice that ended below max_tokens", func() {
		resp := serve([]int{60, 60}, 100)
		Expect(finishReasons(resp)).To(Equal([]string{FinishReasonStop, FinishReasonStop}))
		Expect(resp.Usage.CompletionTokens).To(Equal(120))
	})

	It("reports length only for the choice that reached max_tokens", func() {
		resp := serve([]int{100, 30}, 100)
		Expect(finishReasons(resp)).To(Equal([]string{FinishReasonLength, FinishReasonStop}))
	})

	It("keeps reporting length on a tool request whose choice is built after inference", func() {
		fn := functions.Function{Name: "lookup", Parameters: map[string]any{"type": "object"}}
		resp := serve([]int{100, 100}, 100, fn)
		Expect(finishReasons(resp)).To(Equal([]string{FinishReasonLength}))
	})
})
