// SPDX-License-Identifier: MIT
package promptmarkers_test

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/mudler/LocalAI/pkg/promptmarkers"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPromptMarkers(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Prompt markers suite")
}

var _ = Describe("Rules", func() {
	Describe("the form of a LoRA name", func() {
		DescribeTable("accepts",
			func(prompt string) { Expect(Rules{RefuseFiles: true}.Check(prompt)).To(Succeed()) },
			Entry("no marker", "a fox < 3 > 2, note: ok"),
			Entry("a name", "a fox <lora:style:0.8>"),
			Entry("a file name", "<lora:style.v1.safetensors:1>"),
			Entry("a name with two dots inside", "<lora:style..v2:1>"),
			Entry("a subdirectory", "<lora:sdxl/style:0.8>"),
			Entry("a high noise LoRA", "<lora:|high_noise|style:1>"),
			Entry("an unfinished marker", "what is <lora:"),
		)
		DescribeTable("refuses",
			func(prompt string) { Expect(Rules{}.Check(prompt)).To(MatchError(ErrRefused)) },
			Entry("an absolute path", "a fox <lora:/srv/x.safetensors:1>"),
			Entry("an absolute high noise path", "<lora:|high_noise|/srv/x:1>"),
			Entry("a parent segment", "<lora:../x:1>"),
			Entry("a parent segment in the middle", "<lora:a/../b:1>"),
			Entry("a backslash", `<lora:a\b:1>`),
			Entry("a NUL", "<lora:a\x00b:1>"),
			Entry("a second marker", "<lora:ok:1> <lora:/srv/x:1>"),
			Entry("a marker inside a marker", "<lora:<lora:/srv/x:1>"),
			Entry("a marker without a strength", "<lora:/srv/x>"),
		)
	})

	Describe("the file of a LoRA", func() {
		var models, loras, other string
		BeforeEach(func() {
			base := GinkgoT().TempDir()
			models, other = filepath.Join(base, "models"), filepath.Join(base, "other")
			loras = filepath.Join(models, "loras")
			Expect(os.MkdirAll(loras, 0o750)).To(Succeed())
			Expect(os.MkdirAll(other, 0o750)).To(Succeed())
			for _, f := range []string{filepath.Join(loras, "in.safetensors"), filepath.Join(models, "blob"), filepath.Join(other, "out.safetensors")} {
				Expect(os.WriteFile(f, nil, 0o600)).To(Succeed())
			}
		})
		check := func(name string) error {
			return Rules{LoraDir: loras, Roots: []string{models}}.Check("<lora:" + name + ":1>")
		}

		It("accepts a file of the LoRA directory, and a name with no file", func() {
			Expect(check("in")).To(Succeed())
			Expect(check("in.safetensors")).To(Succeed())
			Expect(check("missing")).To(Succeed())
		})
		It("accepts a link that stays in the model directory", func() {
			Expect(os.Symlink(filepath.Join(models, "blob"), filepath.Join(loras, "linked.safetensors"))).To(Succeed())
			Expect(check("linked")).To(Succeed())
		})
		It("refuses a link that leaves it, in any letter case", func() {
			Expect(os.Symlink(filepath.Join(other, "out.safetensors"), filepath.Join(loras, "Out.safetensors"))).To(Succeed())
			Expect(os.Symlink(other, filepath.Join(loras, "dir"))).To(Succeed())
			for _, name := range []string{"Out", "out", "Out.safetensors", "dir/out"} {
				Expect(check(name)).To(MatchError(ErrRefused), name)
			}
		})
		It("accepts a LoRA directory outside the model directory", func() {
			Expect(Rules{LoraDir: other, Roots: []string{models}}.Check("<lora:out:1>")).To(Succeed())
		})
	})

	DescribeTable("file markers",
		func(prompt string) {
			Expect(Rules{RefuseFiles: true}.Check(prompt)).To(MatchError(ErrRefused))
			Expect(Rules{}.Check(prompt)).To(Succeed())
		},
		Entry("an image", "a fox <image:a.png>"),
		Entry("an embedding", "<embedding:a.pt>"),
		Entry("a marker that appears when a LoRA marker is cut out", "<ima<lora:a:0>ge:a.png>"),
	)
})
