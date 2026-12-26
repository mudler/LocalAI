package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("backend: oh-my-llama.cpp", func() {
	load := func(backend string) config.ModelConfig {
		var cfg config.ModelConfig
		Expect(yaml.Unmarshal([]byte("name: m\nbackend: "+backend+"\nparameters:\n  model: m.gguf\n"), &cfg)).To(Succeed())
		cfg.SetDefaults()
		return cfg
	}

	DescribeTable("loads like llama-cpp",
		func(spelling string) {
			want := load("llama-cpp")
			got := load(spelling)
			Expect(got.Backend).To(Equal("llama-cpp"))
			Expect(got.ContextSize).To(Equal(want.ContextSize))
			Expect(got.Options).To(Equal(want.Options))
			Expect(got.KnownUsecaseStrings).To(Equal(want.KnownUsecaseStrings))
			valid, err := got.Validate()
			Expect(err).ToNot(HaveOccurred())
			Expect(valid).To(BeTrue())
		},
		Entry("dotted", "oh-my-llama.cpp"),
		Entry("hyphenated", "Oh-My-Llama-CPP"),
		Entry("the removed bonsai backend", "bonsai"),
		Entry("a hardware build of the removed bonsai backend", "cuda13-bonsai"),
	)

	It("is canonical for a config that did not come from YAML", func() {
		byDefaults := config.ModelConfig{Backend: "oh-my-llama.cpp"}
		byDefaults.SetDefaults()
		Expect(byDefaults.Backend).To(Equal("llama-cpp"))

		byValidate := config.ModelConfig{Name: "m", Backend: "oh-my-llama.cpp"}
		valid, err := byValidate.Validate()
		Expect(err).ToNot(HaveOccurred())
		Expect(valid).To(BeTrue())
		Expect(byValidate.Backend).To(Equal("llama-cpp"))
	})

	It("has the capabilities of llama-cpp", func() {
		Expect(config.GetBackendCapability("oh-my-llama.cpp")).To(Equal(config.GetBackendCapability("llama-cpp")))
		Expect(config.IsLlamaCppBackend("oh-my-llama.cpp")).To(BeTrue())
	})

	It("leaves other backends alone", func() {
		Expect(load("whisper").Backend).To(Equal("whisper"))
		Expect(load("cuda12-llama-cpp").Backend).To(Equal("cuda12-llama-cpp"))
	})
})
