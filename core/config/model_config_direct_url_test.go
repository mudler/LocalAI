package config

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const directGGUFURL = "https://huggingface.co/ggml-org/models/resolve/main/tinyllamas/stories260K.gguf"

var _ = Describe("Direct model URLs for single-file backends", func() {
	DescribeTable("LoadsLocalModelFile",
		func(backend string, want bool) {
			Expect(LoadsLocalModelFile(backend)).To(Equal(want))
		},
		Entry("llama-cpp", "llama-cpp", true),
		Entry("llama.cpp spelling", "llama.cpp", true),
		Entry("pinned llama-cpp variant", "cuda12-llama-cpp", true),
		Entry("llama-cpp development channel", "llama-cpp-development", true),
		Entry("ik-llama-cpp fork", "ik-llama-cpp", true),
		Entry("pinned ik-llama-cpp fork", "cpu-ik-llama-cpp", true),
		Entry("whisper", "whisper", true),
		Entry("pinned whisper variant", "vulkan-whisper", true),
		Entry("stablediffusion-ggml", "stablediffusion-ggml", true),
		Entry("piper", "piper", true),
		Entry("unknown backend", "", false),
		Entry("unregistered backend", "my-custom-backend", false),
		Entry("mlx", "mlx", false),
		Entry("vllm", "vllm", false),
		Entry("transformers", "transformers", false),
		Entry("diffusers", "diffusers", false),
		Entry("faster-whisper", "faster-whisper", false),
	)

	validate := func(backend, model string) (bool, error) {
		c := ModelConfig{Name: "m", Backend: backend}
		c.Model = model
		return c.Validate()
	}

	It("refuses a direct https URL for llama-cpp and shows the download_files form", func() {
		valid, err := validate("llama-cpp", directGGUFURL)
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("download_files: [{filename: stories260K.gguf, uri: " + directGGUFURL + "}]")))
		Expect(err).To(MatchError(ContainSubstring("parameters: {model: stories260K.gguf}")))
	})

	It("refuses a direct http URL for whisper", func() {
		valid, err := validate("whisper", "http://example.com/ggml-base.bin")
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("download_files")))
	})

	DescribeTable("keeps accepting what loads today",
		func(backend, model string) {
			valid, err := validate(backend, model)
			Expect(err).NotTo(HaveOccurred())
			Expect(valid).To(BeTrue())
		},
		Entry("a local file for llama-cpp", "llama-cpp", "stories260K.gguf"),
		Entry("a resolvable huggingface:// file for llama-cpp (preload downloads it)", "llama-cpp", "huggingface://ggml-org/models/tinyllamas/stories260K.gguf"),
		Entry("an unresolvable repository reference (#7460)", "llama-cpp", "huggingface://mlx-community/Qwen2.5-Coder-1.5B-Instruct-4bit"),
		Entry("a repository URL for mlx", "mlx", "https://huggingface.co/mlx-community/test-model"),
		Entry("a repository URL for vllm", "vllm", "https://huggingface.co/test/my-model"),
		Entry("a file URL for transformers", "transformers", directGGUFURL),
		Entry("a file URL for diffusers", "diffusers", "https://example.com/model.safetensors"),
		Entry("a URL with no backend set", "", directGGUFURL),
	)

	It("leaves the config out at startup and says why when read directly", func() {
		modelsPath := GinkgoT().TempDir()
		bad := filepath.Join(modelsPath, "story.yaml")
		Expect(os.WriteFile(bad, []byte("name: story\nbackend: llama-cpp\nparameters:\n  model: "+directGGUFURL+"\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(modelsPath, "mlx.yaml"), []byte("name: mlx-model\nbackend: mlx\nparameters:\n  model: https://huggingface.co/mlx-community/test-model\n"), 0o644)).To(Succeed())

		loader := NewModelConfigLoader(modelsPath)
		Expect(loader.LoadModelConfigsFromPath(modelsPath)).To(Succeed())
		_, found := loader.GetModelConfig("story")
		Expect(found).To(BeFalse())

		Expect(loader.PreloadWithContext(context.Background(), modelsPath)).To(Succeed())
		mlx, found := loader.GetModelConfig("mlx-model")
		Expect(found).To(BeTrue())
		Expect(mlx.Model).To(Equal("https://huggingface.co/mlx-community/test-model"))

		Expect(loader.ReadModelConfig(bad)).To(MatchError(ContainSubstring("download_files")))
	})
})
