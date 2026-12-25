// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A streamed function_call keeps the id and call_id it was announced with
// when it shows up again in response.completed (and in the stored response
// that previous_response_id replays).
var _ = Describe("Responses stream function_call ids", func() {
	It("uses the streamed ids in response.completed", func() {
		const call = `{"name": "get_weather", "arguments": {"city": "Rome"}}`
		orig := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = orig })
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			return func() (backend.LLMResponse, error) {
				tokenCallback(call, backend.TokenUsage{})
				return backend.LLMResponse{Response: call}, nil
			}, nil
		}
		funcs := functions.Functions{{
			Name: "get_weather",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"city": map[string]any{"type": "string"}},
			},
		}}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/responses", nil)
		c := echo.New().NewContext(req, rec)
		input := &schema.OpenResponsesRequest{Model: "test-model", Input: "hello", Stream: true}
		Expect(handleOpenResponsesStream(c, "resp_test", 1, input, &config.ModelConfig{}, nil, nil, config.NewApplicationConfig(), "hello",
			&schema.OpenAIRequest{Context: req.Context()}, funcs, true, false, nil, nil)).To(Succeed())

		var streamed []schema.ORItemField
		var completed *schema.ORResponseResource
		for _, line := range strings.Split(rec.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
				continue
			}
			var ev schema.ORStreamEvent
			Expect(json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)).To(Succeed())
			if ev.Type == "response.output_item.done" && ev.Item != nil && ev.Item.Type == "function_call" {
				streamed = append(streamed, *ev.Item)
			}
			if ev.Type == "response.completed" {
				completed = ev.Response
			}
		}
		Expect(completed).NotTo(BeNil())
		Expect(streamed).To(HaveLen(1))

		var final []schema.ORItemField
		for _, item := range completed.Output {
			if item.Type == "function_call" {
				final = append(final, item)
			}
		}
		Expect(final).To(HaveLen(1))
		Expect(final[0].Name).To(Equal("get_weather"))
		Expect(final[0].ID).To(Equal(streamed[0].ID))
		Expect(final[0].CallID).To(Equal(streamed[0].CallID))
	})
})
