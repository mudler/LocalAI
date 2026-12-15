package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"gopkg.in/yaml.v3"
)

// ApplyReasoningEffort resolves the effective reasoning effort (request value
// overrides the model config default), stores it on the config so it reaches the
// backend, and maps it onto the enable_thinking toggle.
var _ = Describe("ModelConfig.ApplyReasoningEffort", func() {
	It("uses the request value over the config default", func() {
		c := &config.ModelConfig{ReasoningEffort: "high"}
		c.ApplyReasoningEffort("none")
		Expect(c.ReasoningEffort).To(Equal("none"))
		Expect(c.ReasoningConfig.DisableReasoning).ToNot(BeNil())
		Expect(*c.ReasoningConfig.DisableReasoning).To(BeTrue())
	})

	It("falls back to the config default when the request omits it", func() {
		c := &config.ModelConfig{ReasoningEffort: "none"}
		c.ApplyReasoningEffort("")
		Expect(c.ReasoningEffort).To(Equal("none"))
		Expect(c.ReasoningConfig.DisableReasoning).ToNot(BeNil())
		Expect(*c.ReasoningConfig.DisableReasoning).To(BeTrue())
	})

	It("enables thinking for an explicit effort level", func() {
		c := &config.ModelConfig{}
		c.ApplyReasoningEffort("medium")
		Expect(c.ReasoningEffort).To(Equal("medium"))
		Expect(c.ReasoningConfig.DisableReasoning).ToNot(BeNil())
		Expect(*c.ReasoningConfig.DisableReasoning).To(BeFalse())
	})

	It("enables thinking for the levels above high", func() {
		for _, level := range []string{"xhigh", "max"} {
			c := &config.ModelConfig{}
			c.ApplyReasoningEffort(level)
			Expect(c.ReasoningEffort).To(Equal(level))
			Expect(c.ReasoningConfig.DisableReasoning).ToNot(BeNil())
			Expect(*c.ReasoningConfig.DisableReasoning).To(BeFalse())
		}
	})

	It("does not let a level override an operator's config-level disable", func() {
		for _, level := range []string{"high", "xhigh", "max"} {
			disabled := true
			c := &config.ModelConfig{}
			c.ReasoningConfig.DisableReasoning = &disabled
			c.ApplyReasoningEffort(level)
			Expect(*c.ReasoningConfig.DisableReasoning).To(BeTrue(), level)
		}
	})

	It("is a no-op on the toggle when no effort is set anywhere", func() {
		c := &config.ModelConfig{}
		c.ApplyReasoningEffort("")
		Expect(c.ReasoningEffort).To(Equal(""))
		Expect(c.ReasoningConfig.DisableReasoning).To(BeNil())
	})

	It("treats off like none and disables thinking over a thinking default", func() {
		for _, off := range []string{"off", "OFF"} {
			c := &config.ModelConfig{ReasoningEffort: "low"}
			c.ApplyReasoningEffort(off)
			Expect(c.ReasoningConfig.DisableReasoning).ToNot(BeNil())
			Expect(*c.ReasoningConfig.DisableReasoning).To(BeTrue(), off)
		}
	})
})

// MapReasoningEffort translates the effective effort into the vocabulary of the
// model's chat template (reasoning_effort_map).
var _ = Describe("ModelConfig.MapReasoningEffort", func() {
	qwen := map[string]string{"none": "off", "minimal": "low", "medium": "high"}

	It("translates mapped levels case-insensitively", func() {
		c := &config.ModelConfig{ReasoningEffortMap: qwen}
		Expect(c.MapReasoningEffort("none")).To(Equal("off"))
		Expect(c.MapReasoningEffort("Medium")).To(Equal("high"))
		Expect(c.MapReasoningEffort("minimal")).To(Equal("low"))
	})

	It("passes unmapped and empty values through", func() {
		c := &config.ModelConfig{ReasoningEffortMap: qwen}
		Expect(c.MapReasoningEffort("xhigh")).To(Equal("xhigh"))
		Expect(c.MapReasoningEffort("")).To(Equal(""))
	})

	It("decodes an unquoted off from YAML as the string off", func() {
		var c config.ModelConfig
		Expect(yaml.Unmarshal([]byte("reasoning_effort_map:\n  none: off\n  medium: high\n"), &c)).To(Succeed())
		Expect(c.MapReasoningEffort("none")).To(Equal("off"))
		Expect(c.MapReasoningEffort("medium")).To(Equal("high"))
	})

	It("prefers an exact key, then the smallest key that differs only by case", func() {
		c := &config.ModelConfig{ReasoningEffortMap: map[string]string{"Medium": "a", "MEDIUM": "b", "medium": "c"}}
		for range 50 {
			Expect(c.MapReasoningEffort("medium")).To(Equal("c"))
			Expect(c.MapReasoningEffort("MEDIUM")).To(Equal("b"))
			Expect(c.MapReasoningEffort("mEdIuM")).To(Equal("b"))
		}
	})

	It("is the identity without a map", func() {
		c := &config.ModelConfig{}
		Expect(c.MapReasoningEffort("none")).To(Equal("none"))
		Expect(c.MapReasoningEffort("medium")).To(Equal("medium"))
	})
})
