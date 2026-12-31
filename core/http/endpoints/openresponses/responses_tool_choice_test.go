package openresponses

import (
	"context"
	"net/http/httptest"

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

var _ = Describe("Open Responses tool_choice grammar", func() {
	params := map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}
	orTools := []schema.ORFunctionTool{
		{Type: "function", Name: "get_weather", Parameters: params},
		{Type: "function", Name: "get_time", Parameters: params},
	}

	// endpointGrammar runs ResponsesEndpoint against a stub backend and
	// returns the grammar the backend was asked to follow.
	endpointGrammar := func(toolChoice any) string {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		var grammar string
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			grammar = cfg.Grammar
			return func() (backend.LLMResponse, error) { return backend.LLMResponse{Response: "ok"}, nil }, nil
		}

		cfg := &config.ModelConfig{Name: "m", Backend: "llama-cpp"}
		cfg.SetDefaults()
		request := httptest.NewRequest("POST", "/v1/responses", nil)
		c := echo.New().NewContext(request, httptest.NewRecorder())
		store := false
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.OpenResponsesRequest{
			Model: "m", Input: "Weather in Rome?", Tools: orTools, ToolChoice: toolChoice,
			Store: &store, Context: request.Context(),
		})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(ResponsesEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil)(c)).To(Succeed())
		return grammar
	}

	// websocketGrammar applies the tool_choice the way the WebSocket mode
	// does and returns the grammar addResponseGrammar sets.
	websocketGrammar := func(toolChoice any) string {
		cfg := &config.ModelConfig{Name: "m", Backend: "llama-cpp"}
		cfg.SetDefaults()
		funcs, shouldUseFn := convertORToolsToFunctions(&schema.OpenResponsesRequest{Tools: orTools, ToolChoice: toolChoice}, cfg)
		addResponseGrammar(cfg, funcs, shouldUseFn)
		return cfg.Grammar
	}

	for _, entry := range []struct {
		name    string
		grammar func(any) string
	}{{"/v1/responses", endpointGrammar}, {"WebSocket mode", websocketGrammar}} {
		grammar := entry.grammar
		Context(entry.name, func() {
			It("lets tool_choice required pick any tool, and only a tool", func() {
				g := grammar("required")
				Expect(g).To(ContainSubstring("get_weather"))
				Expect(g).To(ContainSubstring("get_time"))
				Expect(g).NotTo(ContainSubstring("answer"))
			})

			It("still restricts a named tool_choice to that tool", func() {
				g := grammar(map[string]any{"type": "function", "name": "get_time"})
				Expect(g).To(ContainSubstring("get_time"))
				Expect(g).NotTo(ContainSubstring("get_weather"))
			})

			It("keeps the answer action with tool_choice auto", func() {
				g := grammar("auto")
				Expect(g).To(ContainSubstring("get_weather"))
				Expect(g).To(ContainSubstring("answer"))
			})
		})
	}
})
