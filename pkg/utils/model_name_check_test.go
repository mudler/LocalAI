package utils_test

import (
	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ValidateModelName", func() {
	DescribeTable("accepts names inside the models directory", func(name string) {
		Expect(ValidateModelName(name)).To(Succeed())
	},
		Entry("plain", "llama"),
		Entry("file", "llama-3.gguf"),
		Entry("Hugging Face id", "org/model"),
		Entry("tag", "qwen:7b"),
		Entry("one-letter name with a tag", "a:latest"),
		Entry("nested file", "vendor/deep/model.Q4_K_M.gguf"),
		Entry("dots inside a segment", "model..v2"),
		Entry("model URI", "huggingface://org/model/file.gguf"),
		Entry("empty, which callers treat as no model", ""),
	)

	DescribeTable("refuses other names", func(name string) {
		Expect(ValidateModelName(name)).To(MatchError(ErrInvalidModelName))
	},
		Entry("parent", "../model"),
		Entry("parent alone", ".."),
		Entry("parent in the middle", "org/../../model"),
		Entry("parent that stays inside", "org/../model"),
		Entry("backslash parent", `..\model`),
		Entry("absolute", "/srv/model"),
		Entry("drive", `C:\model`),
		Entry("NUL byte", "model\x00"),
	)

	It("lets a configuration file name be absolute, because the join keeps it inside", func() {
		Expect(ValidateModelFile("/model.gguf")).To(Succeed())
		Expect(ValidateModelFile("a/../../model.gguf")).To(MatchError(ErrInvalidModelName))
	})
})
