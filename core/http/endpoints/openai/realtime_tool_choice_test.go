package openai

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("realtime tool_choice grammar", func() {
	params := map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}
	tools := []types.ToolUnion{
		{Function: &types.ToolFunction{Name: "get_weather", Parameters: params}},
		{Function: &types.ToolFunction{Name: "get_time", Parameters: params}},
	}

	// grammar renders a turn with the given tool choice and returns the
	// grammar left on the turn's config for the backend.
	grammar := func(toolChoice *types.ToolChoiceUnion) string {
		cfg := &config.ModelConfig{Name: "m", Backend: "llama-cpp"}
		cfg.SetDefaults()
		m := &wrappedModel{evaluator: templates.NewEvaluator(GinkgoT().TempDir())}
		input := schema.OpenAIRequest{Messages: []schema.Message{{Role: "user", Content: "Weather in Rome?", StringContent: "Weather in Rome?"}}}
		m.renderPredictPrompt(input, cfg, tools, toolChoice)
		return cfg.Grammar
	}

	It("lets tool_choice required pick any tool, and only a tool", func() {
		g := grammar(&types.ToolChoiceUnion{Mode: types.ToolChoiceModeRequired})
		Expect(g).To(ContainSubstring("get_weather"))
		Expect(g).To(ContainSubstring("get_time"))
		Expect(g).NotTo(ContainSubstring("answer"))
	})

	It("still restricts a named tool_choice to that tool", func() {
		g := grammar(&types.ToolChoiceUnion{Function: &types.ToolChoiceFunction{Name: "get_time"}})
		Expect(g).To(ContainSubstring("get_time"))
		Expect(g).NotTo(ContainSubstring("get_weather"))
	})

	It("keeps the answer action with tool_choice auto", func() {
		g := grammar(&types.ToolChoiceUnion{Mode: types.ToolChoiceModeAuto})
		Expect(g).To(ContainSubstring("get_weather"))
		Expect(g).To(ContainSubstring("answer"))
	})
})
