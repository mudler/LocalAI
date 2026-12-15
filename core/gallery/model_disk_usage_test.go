package gallery_test

import (
	"errors"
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

var _ = Describe("ModelDiskIndex", func() {
	var (
		modelsPath string
		state      *system.SystemState
	)

	write := func(rel, content string) {
		p := filepath.Join(modelsPath, rel)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		modelsPath = GinkgoT().TempDir()
		var err error
		state, err = system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
	})

	It("sizes every model in one call and reports shared files once per owner", func() {
		write("a.yaml", "name: a\nparameters:\n  model: shared.gguf\n")
		write("b.yaml", "name: b\nparameters:\n  model: shared.gguf\n")
		write("c.yaml", "name: c\nparameters:\n  model: c.gguf\n")
		write("shared.gguf", string(make([]byte, 500)))
		write("c.gguf", string(make([]byte, 70)))

		idx, err := gallery.ModelDiskIndex(state)
		Expect(err).ToNot(HaveOccurred())
		Expect(idx).To(HaveLen(3))
		Expect(idx["a"].Freed).To(BeZero())
		Expect(idx["a"].Shared).To(ConsistOf(gallery.SharedFile{Path: filepath.Join(modelsPath, "shared.gguf"), Size: 500}))
		Expect(idx["b"].Freed).To(BeZero())
		Expect(idx["c"].Freed).To(Equal(int64(70)))
		Expect(idx["c"].Shared).To(BeEmpty())

		for _, n := range []string{"a", "b", "c"} {
			one, err := gallery.ModelDiskUsage(state, n)
			Expect(err).ToNot(HaveOccurred())
			Expect(one).To(Equal(idx[n].Freed))
		}
	})

	It("reports a configuration that cannot be read", func() {
		write("bad.yaml", "name: [unclosed\n")
		idx, err := gallery.ModelDiskIndex(state)
		Expect(err).ToNot(HaveOccurred())
		Expect(idx["bad"].Err).To(HaveOccurred())
	})
})

var _ = Describe("a model with symbolic links", func() {
	var (
		root, modelsPath, outside string
		state                     *system.SystemState
	)

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		modelsPath = filepath.Join(root, "models")
		outside = filepath.Join(root, "outside")
		Expect(os.MkdirAll(modelsPath, 0o755)).To(Succeed())
		Expect(os.MkdirAll(outside, 0o755)).To(Succeed())
		var err error
		state, err = system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
	})

	It("counts a linked weight file as the link, and a delete keeps the target", func() {
		target := filepath.Join(outside, "big.gguf")
		Expect(os.WriteFile(target, make([]byte, 100000), 0o644)).To(Succeed())
		Expect(os.Symlink(target, filepath.Join(modelsPath, "w.gguf"))).To(Succeed())
		Expect(os.WriteFile(filepath.Join(modelsPath, "a.yaml"), []byte("name: a\nparameters:\n  model: w.gguf\n"), 0o644)).To(Succeed())

		n, err := gallery.ModelDiskUsage(state, "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeNumerically("<", 1000))

		Expect(gallery.DeleteModelFromSystem(state, "a")).To(Succeed())
		Expect(filepath.Join(modelsPath, "w.gguf")).NotTo(BeAnExistingFile())
		Expect(target).To(BeARegularFile())
	})

	It("does not delete a file that a linked directory leads out of the models directory", func() {
		secret := filepath.Join(outside, "secret.bin")
		Expect(os.WriteFile(secret, make([]byte, 5000), 0o644)).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(modelsPath, "link"))).To(Succeed())
		Expect(os.WriteFile(filepath.Join(modelsPath, "a.yaml"), []byte("name: a\nparameters:\n  model: link/secret.bin\n"), 0o644)).To(Succeed())

		n, err := gallery.ModelDiskUsage(state, "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeZero())

		err = gallery.DeleteModelFromSystem(state, "a")
		var incomplete *gallery.IncompleteDeleteError
		Expect(errors.As(err, &incomplete)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("outside the models directory"))
		Expect(secret).To(BeARegularFile())
	})
})

var _ = Describe("a file that another model names in its configuration", func() {
	var (
		modelsPath string
		state      *system.SystemState
	)

	write := func(rel, content string) {
		p := filepath.Join(modelsPath, rel)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		modelsPath = GinkgoT().TempDir()
		var err error
		state, err = system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
		write("owner.yaml", "name: owner\nparameters:\n  model: w.gguf\n")
		write("w.gguf", string(make([]byte, 400)))
	})

	DescribeTable("stays when the owner is deleted",
		func(user string) {
			write("user.yaml", "name: user\nparameters:\n  model: other.gguf\n"+user)

			n, err := gallery.ModelDiskUsage(state, "owner")
			Expect(err).ToNot(HaveOccurred())
			Expect(n).To(BeZero(), "a shared file is not freed")

			Expect(gallery.DeleteModelFromSystem(state, "owner")).To(Succeed())
			Expect(filepath.Join(modelsPath, "w.gguf")).To(BeARegularFile())
			Expect(filepath.Join(modelsPath, "owner.yaml")).NotTo(BeAnExistingFile())
		},
		Entry("draft_model", "draft_model: w.gguf\n"),
		Entry("lora_adapter", "lora_adapter: w.gguf\n"),
		Entry("lora_adapters", "lora_adapters:\n  - w.gguf\n"),
		Entry("lora_base", "lora_base: w.gguf\n"),
		Entry("mmproj", "mmproj: w.gguf\n"),
		Entry("diffusers control_net", "diffusers:\n  control_net: w.gguf\n"),
		Entry("diffusers clip_model", "diffusers:\n  clip_model: w.gguf\n"),
		Entry("download_files", "download_files:\n  - filename: w.gguf\n    uri: https://example.com/w.gguf\n"),
	)

	It("is freed once no model names it", func() {
		n, err := gallery.ModelDiskUsage(state, "owner")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(int64(400)))
	})
})
