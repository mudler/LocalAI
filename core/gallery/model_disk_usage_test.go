package gallery_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("ModelDiskUsage", func() {
	var (
		modelsPath string
		state      *system.SystemState
	)

	write := func(rel string, size int) {
		p := filepath.Join(modelsPath, rel)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, make([]byte, size), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		modelsPath = GinkgoT().TempDir()
		var err error
		state, err = system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
	})

	It("counts the weights, the projector and the gallery files", func() {
		write("a.yaml", 10)
		Expect(os.WriteFile(filepath.Join(modelsPath, "a.yaml"),
			[]byte("name: a\nparameters:\n  model: a/w.gguf\nmmproj: a/p.gguf\n"), 0o644)).To(Succeed())
		write("a/w.gguf", 1000)
		write("a/p.gguf", 200)

		n, err := gallery.ModelDiskUsage(state, "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(int64(1200)))
	})

	It("does not count a file that another model also uses", func() {
		cfg := []byte("name: x\nparameters:\n  model: shared.gguf\n")
		Expect(os.WriteFile(filepath.Join(modelsPath, "a.yaml"), cfg, 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(modelsPath, "b.yaml"), cfg, 0o644)).To(Succeed())
		write("shared.gguf", 500)

		n, err := gallery.ModelDiskUsage(state, "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeZero())
	})

	It("counts a missing file as zero", func() {
		Expect(os.WriteFile(filepath.Join(modelsPath, "a.yaml"),
			[]byte("name: a\nparameters:\n  model: gone.gguf\n"), 0o644)).To(Succeed())
		n, err := gallery.ModelDiskUsage(state, "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeZero())
	})
})
