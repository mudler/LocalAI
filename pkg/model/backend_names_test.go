package model_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/model"
)

var _ = Describe("oh-my-llama.cpp names", func() {
	DescribeTable("resolve to the llama-cpp backend",
		func(in, want string) {
			Expect(model.ResolveBrandName(in)).To(Equal(want))
		},
		Entry("dotted", "oh-my-llama.cpp", "llama-cpp"),
		Entry("hyphenated", "oh-my-llama-cpp", "llama-cpp"),
		Entry("any case", "Oh-My-LLama.CPP", "llama-cpp"),
		Entry("gallery qualified", "localai@oh-my-llama.cpp", "localai@llama-cpp"),
		Entry("canonical", "llama-cpp", "llama-cpp"),
		Entry("unrelated", "whisper", "whisper"),
		Entry("unrelated spelling is kept", "Llama.cpp", "Llama.cpp"),
		Entry("no new hardware variants", "cuda12-oh-my-llama-cpp", "cuda12-oh-my-llama-cpp"),
		Entry("fork", "ik-llama-cpp", "ik-llama-cpp"),
		Entry("empty", "", ""),
	)

	It("resolves the names when a model is loaded", func() {
		Expect(model.CanonicalBackend("oh-my-llama.cpp")).To(Equal(model.LLamaCPP))
		Expect(model.CanonicalBackend("OH-MY-LLAMA-CPP")).To(Equal(model.LLamaCPP))
	})

	It("gives llama-cpp its display name only", func() {
		Expect(model.BackendDisplayName("llama-cpp")).To(Equal("oh-my-llama.cpp"))
		Expect(model.BackendDisplayName("llama-cpp-development")).To(Equal("oh-my-llama.cpp"))
		Expect(model.BackendDisplayName("cuda12-llama-cpp")).To(BeEmpty())
		Expect(model.BackendDisplayName("whisper")).To(BeEmpty())
	})
})

var _ = Describe("names of removed backends", func() {
	DescribeTable("run on the backend that replaced them",
		func(in, want string) {
			Expect(model.ResolveModelBackend(in)).To(Equal(want))
			Expect(model.CanonicalBackend(in)).To(Equal(want))
		},
		Entry("bonsai", "bonsai", "llama-cpp"),
		Entry("any case", "Bonsai", "llama-cpp"),
		Entry("development channel", "bonsai-development", "llama-cpp"),
		Entry("hardware build", "cuda13-bonsai", "llama-cpp"),
		Entry("hardware development build", "cuda13-nvidia-l4t-arm64-bonsai-development", "llama-cpp"),
		Entry("brand name", "oh-my-llama.cpp", "llama-cpp"),
		Entry("rfdetr", "rfdetr", "rfdetr-cpp"),
		Entry("rfdetr hardware build", "cuda12-rfdetr", "rfdetr-cpp"),
		Entry("rfdetr development channel", "cpu-rfdetr-development", "rfdetr-cpp"),
		Entry("native rfdetr-cpp is kept", "rfdetr-cpp", "rfdetr-cpp"),
		Entry("nemo", "nemo", "parakeet-cpp"),
		Entry("nemo hardware build", "rocm-nemo", "parakeet-cpp"),
		Entry("nemo-speech-cpp is kept", "nemo-speech-cpp", "nemo-speech-cpp"),
		Entry("custom backend", "my-bonsai", "my-bonsai"),
		Entry("pinned llama-cpp", "cuda12-llama-cpp", "cuda12-llama-cpp"),
		Entry("unrelated", "whisper", "whisper"),
		Entry("empty", "", ""),
	)

	It("keeps a gallery prefix", func() {
		Expect(model.ResolveModelBackend("localai@bonsai")).To(Equal("localai@llama-cpp"))
	})

	It("keeps the name for the operations on an installed backend", func() {
		Expect(model.ResolveBrandName("bonsai")).To(Equal("bonsai"))
		Expect(model.ResolveBrandName("cpu-bonsai")).To(Equal("cpu-bonsai"))
	})
})
