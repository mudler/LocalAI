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

var _ = Describe("ChatEndpoint response_format with thinking", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	It("marks ResponseFormatGrammar and keeps direct JSON in content under a think-prefill template", func() {
		var capturedCfg config.ModelConfig
		payload := `{"name":"hammer","count":3}`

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
			capturedCfg = *c
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(payload, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: payload}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{
			Name:            "qwen3-test",
			Backend:         "llama-cpp",
			ReasoningEffort: "low",
			TemplateConfig: config.TemplateConfig{
				UseTokenizerTemplate: true,
				Chat:                 "{% if enable_thinking %}<think>{% endif %}",
			},
			ResponseFormatMap: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "thing",
					"strict": true,
					"schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":  map[string]any{"type": "string"},
							"count": map[string]any{"type": "integer"},
						},
						"required":             []string{"name", "count"},
						"additionalProperties": false,
					},
				},
			},
		}

		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "qwen3-test"}},
			Messages:          userMessages("Return hammer count 3"),
			Context:           ctx,
			Cancel:            cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())

		Expect(capturedCfg.ResponseFormatGrammar).To(BeTrue())
		Expect(capturedCfg.Grammar).NotTo(BeEmpty())

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Choices).To(HaveLen(1))
		Expect(resp.Choices[0].Message.Content).To(Equal(payload))
		Expect(resp.Choices[0].Message.Reasoning).To(BeNil())
	})

	It("clears ResponseFormatGrammar when a Go tool-call grammar replaces the grammar", func() {
		var capturedCfg config.ModelConfig
		reply := `{"function":"lookup","arguments":{"q":"x"}}`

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
			capturedCfg = *c
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(reply, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: reply}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{
			Name:              "tool-and-rf",
			Backend:           "llama-cpp",
			ResponseFormatMap: map[string]any{"type": "json_object"},
		}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "tool-and-rf"}},
			Messages:          userMessages("Call lookup"),
			Functions: []functions.Function{{
				Name:       "lookup",
				Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
			}},
			Context: ctx,
			Cancel:  cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())

		Expect(capturedCfg.ResponseFormatGrammar).To(BeFalse())
	})

	It("keeps the Go grammar when the request sends tools and no_grammar is set", func() {
		var capturedCfg config.ModelConfig
		reply := `{"answer":"ok"}`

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
			capturedCfg = *c
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback(reply, backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: reply}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{
			Name:              "tools-no-grammar-rf",
			Backend:           "llama-cpp",
			ResponseFormatMap: map[string]any{"type": "json_object"},
		}
		cfg.FunctionsConfig.GrammarConfig.NoGrammar = true
		lookup := functions.Function{
			Name:       "lookup",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "tools-no-grammar-rf"}},
			Messages:          userMessages("Call lookup"),
			Functions:         []functions.Function{lookup},
			Tools:             []functions.Tool{{Type: "function", Function: lookup}},
			Context:           ctx,
			Cancel:            cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())

		Expect(capturedCfg.Grammar).NotTo(BeEmpty())
		Expect(capturedCfg.ResponseFormatGrammar).To(BeFalse())
	})
})
