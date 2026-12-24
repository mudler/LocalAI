// SPDX-License-Identifier: MIT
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
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Responses text_format", func() {
	// respond runs a non-streaming /v1/responses request with textFormat and
	// returns the config the backend was called with (nil if not called).
	respond := func(textFormat any) (*config.ModelConfig, *httptest.ResponseRecorder) {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		var used *config.ModelConfig
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			used = cfg
			return func() (backend.LLMResponse, error) {
				return backend.LLMResponse{Response: `{"city":"Paris"}`}, nil
			}, nil
		}

		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/v1/responses", nil)
		c := echo.New().NewContext(request, recorder)
		store := false
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.OpenResponsesRequest{
			Model: "test-model", Input: "Where is the Eiffel Tower?",
			TextFormat: textFormat, Store: &store, Context: request.Context(),
		})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		err := ResponsesEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil)(c)
		Expect(err).NotTo(HaveOccurred())
		return used, recorder
	}

	It("constrains the answer to a json_schema", func() {
		used, recorder := respond(map[string]any{
			"type": "json_schema",
			"name": "place",
			"schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"city": map[string]any{"type": "string"}},
				"required":   []any{"city"},
			},
		})
		Expect(recorder.Code).To(Equal(200))
		Expect(used).NotTo(BeNil())
		Expect(used.Grammar).To(ContainSubstring("city"))
		Expect(used.ResponseFormatGrammar).To(BeTrue())
		Expect(used.ResponseFormatMap).To(HaveKeyWithValue("type", "json_schema"))
	})

	It("constrains the answer to JSON for json_object", func() {
		used, recorder := respond(map[string]any{"type": "json_object"})
		Expect(recorder.Code).To(Equal(200))
		Expect(used).NotTo(BeNil())
		Expect(used.Grammar).To(Equal(functions.JSONBNF))
	})

	It("leaves plain text unconstrained", func() {
		used, recorder := respond(map[string]any{"type": "text"})
		Expect(recorder.Code).To(Equal(200))
		Expect(used).NotTo(BeNil())
		Expect(used.Grammar).To(BeEmpty())
		Expect(used.ResponseFormatGrammar).To(BeFalse())
	})

	It("rejects a json_schema it cannot build a grammar from", func() {
		used, recorder := respond(map[string]any{
			"type": "json_schema",
			"name": "broken",
			"schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"item": map[string]any{"$ref": "#/$defs/missing"}},
			},
		})
		Expect(recorder.Code).To(Equal(400))
		Expect(recorder.Body.String()).To(ContainSubstring("text_format"))
		Expect(used).To(BeNil())
	})
})
