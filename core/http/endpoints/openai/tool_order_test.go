package openai

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// llama.cpp lets a model write optional properties only in the order the
// schema lists them, so the order the caller declared must reach the backend.
var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"contacts":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"}},"required":["name"]}}},"required":["contacts"]}`

	It("reaches the backend from a chat completion request", func() {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		var got string
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			got = tools
			return func() (backend.LLMResponse, error) { return backend.LLMResponse{Response: "ok"}, nil }, nil
		}

		req := &schema.OpenAIRequest{}
		Expect(json.Unmarshal([]byte(`{"model":"m","tools":[{"type":"function","function":{"name":"save","parameters":`+authored+`}}]}`), req)).To(Succeed())
		req.Context = context.Background()
		_, _, _, err := ComputeChoices(req, "", &config.ModelConfig{}, nil, config.NewApplicationConfig(), nil,
			func(string, *[]schema.Choice) {}, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(ContainSubstring(authored))
	})

	It("reaches the backend from a realtime session", func() {
		var tools []types.ToolUnion
		Expect(json.Unmarshal([]byte(`[{"type":"function","name":"save","parameters":`+authored+`}]`), &tools)).To(Succeed())
		got, _ := realtimeToolsJSON(tools, nil)
		Expect(got).To(ContainSubstring(authored))
	})

	It("reaches the backend from realtime parameters given as a JSON string", func() {
		got, _ := realtimeToolsJSON([]types.ToolUnion{{Function: &types.ToolFunction{Name: "save", Parameters: authored}}}, nil)
		Expect(got).To(ContainSubstring(authored))
	})
})
