package openai

import (
	"context"
	"encoding/json"
	"fmt"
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

// With n > 1 (or several prompts) every returned choice must carry its own
// position as "index", as OpenAI does. Clients that key choices by index
// otherwise collapse the alternatives into one.
var _ = Describe("non-streaming choice index", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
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
				call++
				return backend.LLMResponse{Response: fmt.Sprintf("answer %d", call)}, nil
			}, nil
		}
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	newRequest := func(n int) *schema.OpenAIRequest {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		return &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "test-model"},
				N:                 n,
			},
			Context: ctx,
			Cancel:  cancel,
		}
	}

	serve := func(path string, input *schema.OpenAIRequest, cfg *config.ModelConfig, h echo.HandlerFunc) schema.OpenAIResponse {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(h(c)).To(Succeed())
		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed(), rec.Body.String())
		return resp
	}

	indexes := func(resp schema.OpenAIResponse) []int {
		out := []int{}
		for _, ch := range resp.Choices {
			out = append(out, ch.Index)
		}
		return out
	}

	It("numbers the n completions of /v1/completions", func() {
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello"}
		resp := serve("/v1/completions", newRequest(3), cfg,
			CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig()))
		Expect(indexes(resp)).To(Equal([]int{0, 1, 2}))
	})

	It("numbers the completions of every prompt of /v1/completions", func() {
		cfg := &config.ModelConfig{}
		cfg.PromptStrings = []string{"hello", "world"}
		resp := serve("/v1/completions", newRequest(2), cfg,
			CompletionEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig()))
		Expect(indexes(resp)).To(Equal([]int{0, 1, 2, 3}))
		Expect(resp.Choices[3].Text).To(Equal("answer 4"))
	})

	It("numbers the n edits of /v1/edits", func() {
		cfg := &config.ModelConfig{}
		cfg.InputStrings = []string{"hello"}
		resp := serve("/v1/edits", newRequest(2), cfg,
			EditEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig()))
		Expect(indexes(resp)).To(Equal([]int{0, 1}))
	})

	It("numbers the n choices of /v1/chat/completions", func() {
		input := newRequest(2)
		input.Messages = userMessages("hi")
		cfg := &config.ModelConfig{Name: "test-model"}
		resp := serve("/v1/chat/completions", input, cfg,
			ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil))
		Expect(indexes(resp)).To(Equal([]int{0, 1}))
		Expect(resp.Choices[1].Message.Content).To(Equal("answer 2"))
	})
})
