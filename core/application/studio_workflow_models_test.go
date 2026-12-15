package application

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
)

// Regression: the automations JSON Extractor and Decision nodes resolve
// their model per call through adapterConfig, which never follows alias
// hops — an alias name resolved to the alias stub with an empty Backend and
// inference failed downstream. resolvedAdapterConfig follows one alias hop
// (the same resolution LoadResolvedModelConfig does), so an automation node
// referencing an alias gets the target's full config.
var _ = Describe("resolvedAdapterConfig alias resolution", func() {
	var (
		tmpDir string
		app    *Application
	)

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "resolved-adapter-config-*")
		Expect(err).NotTo(HaveOccurred())

		appCfg := &config.ApplicationConfig{
			SystemState: &system.SystemState{Model: system.Model{ModelsPath: tmpDir}},
		}
		app = &Application{
			backendLoader:     config.NewModelConfigLoader(tmpDir),
			applicationConfig: appCfg,
		}
	})

	AfterEach(func() {
		_ = os.RemoveAll(tmpDir)
	})

	// writeCfg seeds both the on-disk YAML and the in-memory cache, like the
	// router_factories specs.
	writeCfg := func(name, body string) {
		Expect(os.WriteFile(filepath.Join(tmpDir, name+".yaml"), []byte(body), 0644)).To(Succeed())
		Expect(app.backendLoader.LoadModelConfigsFromPath(tmpDir)).To(Succeed())
		_, ok := app.backendLoader.GetModelConfig(name)
		Expect(ok).To(BeTrue(), "config must be loaded before the spec runs")
	}

	It("resolves an alias one hop to the target's full config", func() {
		writeCfg("real-llm", "name: real-llm\nbackend: llama-cpp\nparameters:\n  model: real-llm.gguf\n")
		writeCfg("via-alias", "name: via-alias\nalias: real-llm\n")

		resolved := app.resolvedAdapterConfig("via-alias")
		Expect(resolved).NotTo(BeNil())
		Expect(resolved.IsAlias()).To(BeFalse())
		Expect(resolved.Name).To(Equal("real-llm"))
		Expect(resolved.Backend).NotTo(BeEmpty(), "the alias stub has an empty Backend; the target's must come through")
		Expect(resolved.Backend).To(Equal("llama-cpp"))
		Expect(resolved.Model).To(Equal("real-llm.gguf"))
	})

	It("returns a non-alias config unchanged", func() {
		writeCfg("direct-llm", "name: direct-llm\nbackend: llama-cpp\nthreads: 3\nparameters:\n  model: direct-llm.gguf\n")

		cfg := app.resolvedAdapterConfig("direct-llm")
		Expect(cfg).NotTo(BeNil())
		Expect(cfg.Name).To(Equal("direct-llm"))
		Expect(cfg.Backend).To(Equal("llama-cpp"))
		Expect(cfg.Model).To(Equal("direct-llm.gguf"))
		Expect(cfg.Threads).NotTo(BeNil())
		Expect(*cfg.Threads).To(Equal(3), "explicit config values must survive resolution")
	})

	It("returns nil for an unknown model", func() {
		Expect(app.resolvedAdapterConfig("missing")).To(BeNil())
	})

	It("re-resolves on every call so edits take effect at once", func() {
		writeCfg("real-llm", "name: real-llm\nbackend: llama-cpp\nparameters:\n  model: real-llm.gguf\n")
		writeCfg("via-alias", "name: via-alias\nalias: real-llm\n")

		Expect(app.resolvedAdapterConfig("via-alias").Backend).To(Equal("llama-cpp"))

		// The resolution must not be captured at construction: repointing
		// the alias takes effect on the next call.
		writeCfg("other-llm", "name: other-llm\nbackend: vllm-cpp\nparameters:\n  model: other-llm.gguf\n")
		writeCfg("via-alias", "name: via-alias\nalias: other-llm\n")
		Expect(app.resolvedAdapterConfig("via-alias").Backend).To(Equal("vllm-cpp"))

		// Removing the target makes the alias unresolvable.
		app.backendLoader.RemoveModelConfig("other-llm")
		Expect(os.Remove(filepath.Join(tmpDir, "other-llm.yaml"))).To(Succeed())
		Expect(app.resolvedAdapterConfig("via-alias")).To(BeNil())
	})
})