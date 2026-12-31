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
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ChatEndpoint tool_choice grammar", func() {
	var grammar string

	BeforeEach(func() {
		orig := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = orig })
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
			grammar = c.Grammar
			return func() (backend.LLMResponse, error) { return backend.LLMResponse{Response: "ok"}, nil }, nil
		}
	})

	tools := func() []functions.Function {
		params := map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}
		return []functions.Function{{Name: "get_weather", Parameters: params}, {Name: "get_time", Parameters: params}}
	}

	// run calls the endpoint the way the request middleware leaves it: the
	// tool_choice already applied to the config.
	run := func(apply func(*config.ModelConfig)) {
		cfg := &config.ModelConfig{Name: "m", Backend: "llama-cpp"}
		cfg.SetDefaults()
		apply(cfg)
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		fns := tools()
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "m"}},
			Messages:          []schema.Message{{Role: "user", Content: "Weather in Rome?", StringContent: "Weather in Rome?"}},
			Functions:         fns,
			Context:           ctx,
			Cancel:            cancel,
		}
		for _, f := range fns {
			input.Tools = append(input.Tools, functions.Tool{Type: "function", Function: f})
		}
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())
	}

	It("lets tool_choice required pick any tool, and only a tool", func() {
		run(func(cfg *config.ModelConfig) { cfg.SetFunctionCallString("required") })
		Expect(grammar).To(ContainSubstring("get_weather"))
		Expect(grammar).To(ContainSubstring("get_time"))
		Expect(grammar).NotTo(ContainSubstring("answer"))
	})

	It("still restricts a named tool_choice to that tool", func() {
		run(func(cfg *config.ModelConfig) { cfg.SetFunctionCallNameString("get_time") })
		Expect(grammar).To(ContainSubstring("get_time"))
		Expect(grammar).NotTo(ContainSubstring("get_weather"))
	})

	It("keeps the answer action with tool_choice auto", func() {
		run(func(cfg *config.ModelConfig) {})
		Expect(grammar).To(ContainSubstring("get_weather"))
		Expect(grammar).To(ContainSubstring("answer"))
	})
})
