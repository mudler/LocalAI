package config

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A failover chain has no backend and no templates of its own, so what it can
// do comes from its targets.
var _ = Describe("Failover chain capabilities", func() {
	const (
		chat   = "backend: llama-cpp\ntemplate:\n  chat: c\n"
		vision = "backend: llama-cpp\nknown_usecases: [chat, vision]\n"
		tts    = "backend: piper\n"
	)
	chain := func(targets ...string) string {
		out := "failover:\n  targets:\n"
		for _, t := range targets {
			out += "    - model: " + t + "\n"
		}
		return out
	}
	load := func(models map[string]string) *ModelConfigLoader {
		dir := GinkgoT().TempDir()
		for name, body := range models {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte("name: "+name+"\n"+body), 0600)).To(Succeed())
		}
		cl := NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		return cl
	}
	get := func(cl *ModelConfigLoader, name string) *ModelConfig {
		c, ok := cl.GetModelConfig(name)
		Expect(ok).To(BeTrue())
		return &c
	}

	It("has the usecases that all targets have, aliases resolved", func() {
		cl := load(map[string]string{
			"a": chat, "b": vision, "voice": tts,
			"alias-b": "alias: b\n",
			"chain":   chain("a", "alias-b"),
			"mixed":   chain("a", "voice"),
		})
		c := get(cl, "chain")
		Expect(c.HasUsecases(FLAG_CHAT)).To(BeTrue())
		Expect(c.HasUsecases(FLAG_TTS)).To(BeFalse())
		Expect(c.Capabilities()).To(ContainElement(UsecaseChat))
		Expect(c.Capabilities()).ToNot(ContainElement(UsecaseVision))
		Expect(c.VisionSupported()).To(BeFalse())
		Expect(c.InputModalities()).To(Equal([]string{ModalityText}))
		Expect(c.UsecaseStrings()).To(ContainElement("FLAG_CHAT"))

		mixed := get(cl, "mixed")
		Expect(mixed.HasUsecases(FLAG_CHAT)).To(BeFalse())
		Expect(mixed.HasUsecases(FLAG_TTS)).To(BeFalse())
	})

	It("accepts images only when every target does", func() {
		cl := load(map[string]string{"a": vision, "b": vision, "chain": chain("a", "b")})
		c := get(cl, "chain")
		Expect(c.VisionSupported()).To(BeTrue())
		Expect(c.InputModalities()).To(Equal([]string{ModalityText, ModalityImage}))
	})

	It("is listed by usecase filters", func() {
		cl := load(map[string]string{"a": chat, "b": chat, "chain": chain("a", "b")})
		var names []string
		for _, c := range cl.GetModelConfigsByFilter(BuildUsecaseFilterFn(FLAG_CHAT)) {
			names = append(names, c.Name)
		}
		Expect(names).To(ContainElement("chain"))
		for _, c := range cl.GetAllModelsConfigs() {
			Expect(c.HasUsecases(FLAG_CHAT)).To(BeTrue(), c.Name)
		}
	})

	It("keeps the known_usecases that the chain declares", func() {
		cl := load(map[string]string{"a": chat, "b": chat, "chain": "known_usecases: [embeddings]\n" + chain("a", "b")})
		c := get(cl, "chain")
		Expect(c.HasUsecases(FLAG_EMBEDDINGS)).To(BeTrue())
		Expect(c.HasUsecases(FLAG_CHAT)).To(BeFalse())
	})

	It("follows a change of a target", func() {
		cl := load(map[string]string{"a": chat, "b": chat, "chain": chain("a", "b")})
		cl.UpdateModelConfig("b", func(c *ModelConfig) {
			c.TemplateConfig.Chat = ""
			c.KnownUsecases = nil
		})
		Expect(get(cl, "chain").HasUsecases(FLAG_CHAT)).To(BeFalse())
	})

	It("does not record inherited usecases as declared by the chain", func() {
		cl := load(map[string]string{"a": chat, "b": chat, "chain": chain("a", "b")})
		c := get(cl, "chain")
		c.SetDefaults()
		Expect(c.KnownUsecaseStrings).ToNot(ContainElement("FLAG_CHAT"))
	})

	It("inherits the usecases of models that are bound by name", func() {
		body := "backend: llama-cpp\nknown_usecases: [score]\n"
		cl := load(map[string]string{"a": body, "b": body, "chain": chain("a", "b")})
		Expect(get(cl, "chain").HasUsecases(FLAG_SCORE)).To(BeTrue())
	})

	It("reports the limits that are safe on every target", func() {
		cl := load(map[string]string{
			"a":     "backend: kokoro\ncontext_size: 16384\ntts:\n  voices: [{name: one}, {name: two}]\n",
			"b":     "backend: kokoro\ncontext_size: 8192\ntts:\n  voices: [{name: two}, {name: three}]\n",
			"chain": chain("a", "b"),
		})
		c := get(cl, "chain")
		Expect(c.ChainContextSize()).To(Equal(8192))
		Expect(TTSVoicesForModel(c)).To(Equal([]TTSVoice{{Name: "two"}}))
	})

	It("offers the MCP servers that all targets share", func() {
		mcp := func(url string) string {
			return "backend: llama-cpp\nmcp:\n  remote: |\n    {\"mcpServers\": {\"w\": {\"url\": \"" + url + "\"}}}\n"
		}
		cl := load(map[string]string{
			"a": mcp("http://one.invalid"), "b": mcp("http://one.invalid"), "other": mcp("http://two.invalid"),
			"chain": chain("a", "b"), "mixed": chain("a", "other"),
		})
		shared := get(cl, "chain").EffectiveMCP()
		Expect(shared.HasMCPServers()).To(BeTrue())
		differing := get(cl, "mixed").EffectiveMCP()
		Expect(differing.HasMCPServers()).To(BeFalse())
	})
})
