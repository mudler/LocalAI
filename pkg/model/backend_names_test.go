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
