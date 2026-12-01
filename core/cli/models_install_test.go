package cli

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
)

var _ = Describe("resolveInstallTarget", func() {
	entry := &gallery.GalleryModel{}
	entry.Name = "qwen3-0.6b"
	entry.Gallery = config.Gallery{Name: "localai"}
	models := []*gallery.GalleryModel{entry}

	It("returns the gallery entry for a gallery name", func() {
		m, err := resolveInstallTarget(models, "qwen3-0.6b")
		Expect(err).ToNot(HaveOccurred())
		Expect(m).To(BeIdenticalTo(entry))

		m, err = resolveInstallTarget(models, "localai@qwen3-0.6b")
		Expect(err).ToNot(HaveOccurred())
		Expect(m).To(BeIdenticalTo(entry))
	})

	DescribeTable("passes OCI references through without a gallery entry",
		func(ref string) {
			m, err := resolveInstallTarget(models, ref)
			Expect(err).ToNot(HaveOccurred())
			Expect(m).To(BeNil())
		},
		Entry("oci://", "oci://registry.example/model:latest"),
		Entry("ollama://", "ollama://gemma:2b"),
		Entry("ocifile://", "ocifile:///models/image.tar"),
		Entry("quay.io image", "quay.io/org/model:latest"),
	)

	// A URL used to log "model not found" and exit 0 without installing.
	DescribeTable("refuses anything else with the accepted forms",
		func(arg string) {
			m, err := resolveInstallTarget(models, arg)
			Expect(m).To(BeNil())
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(arg))
			Expect(err.Error()).To(ContainSubstring("gallery model name"))
			Expect(err.Error()).To(ContainSubstring("OCI reference"))
			Expect(err.Error()).To(ContainSubstring("local-ai run <url>"))
		},
		Entry("https URL", "https://huggingface.co/org/repo/resolve/main/model.gguf"),
		Entry("huggingface:// URI", "huggingface://org/repo/model.gguf"),
		Entry("unknown name", "no-such-model"),
	)
})
