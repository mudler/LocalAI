package gallery_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("oh-my-llama.cpp backend alias", func() {
	var (
		dir       string
		state     *system.SystemState
		galleries []config.Gallery
		ml        *model.ModelLoader
	)

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		src := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())

		index, err := yaml.Marshal([]map[string]any{
			{"name": "llama-cpp", "capabilities": map[string]string{"default": "cpu-llama-cpp"}},
			{"name": "cpu-llama-cpp", "uri": src},
		})
		Expect(err).ToNot(HaveOccurred())
		// A file gallery has to live inside the backends path.
		file := filepath.Join(dir, "index.yaml")
		Expect(os.WriteFile(file, index, 0o644)).To(Succeed())
		galleries = []config.Gallery{{Name: "test", URL: "file://" + file}}

		state = system.NewCapabilityState("default", system.WithBackendPath(dir))
		ml = model.NewModelLoader(state)
	})

	install := func(name string) error {
		return InstallBackendFromGallery(context.Background(), galleries, state, ml, name, nil, true, false)
	}

	// A gallery qualified name keeps its prefix in the meta directory, as
	// "test@llama-cpp" does.
	DescribeTable("installs and deletes llama-cpp under its own name",
		func(name, metaDir string) {
			Expect(install(name)).To(Succeed())
			entries, err := os.ReadDir(dir)
			Expect(err).ToNot(HaveOccurred())
			var names []string
			for _, e := range entries {
				if e.IsDir() {
					names = append(names, e.Name())
				}
			}
			Expect(names).To(ConsistOf(metaDir, "cpu-llama-cpp"))

			Expect(DeleteBackendFromSystem(state, name)).To(Succeed())
			entries, err = os.ReadDir(dir)
			Expect(err).ToNot(HaveOccurred())
			Expect(entries).To(HaveLen(1), "only the gallery index is left")
		},
		Entry("dotted", "oh-my-llama.cpp", "llama-cpp"),
		Entry("hyphenated", "Oh-My-Llama-CPP", "llama-cpp"),
		Entry("gallery qualified", "test@oh-my-llama.cpp", "test@llama-cpp"),
	)

	Describe("the removed bonsai backend", func() {
		dirs := func() []string {
			entries, err := os.ReadDir(dir)
			Expect(err).ToNot(HaveOccurred())
			var names []string
			for _, e := range entries {
				if e.IsDir() {
					names = append(names, e.Name())
				}
			}
			return names
		}

		// The two directories that a release with the bonsai backend left.
		leaveInstalled := func() {
			for name, metadata := range map[string]string{
				"bonsai":     `{"name":"bonsai","meta_backend_for":"cpu-bonsai"}`,
				"cpu-bonsai": `{"name":"cpu-bonsai","alias":"bonsai"}`,
			} {
				Expect(os.MkdirAll(filepath.Join(dir, name), 0o750)).To(Succeed())
				Expect(os.WriteFile(filepath.Join(dir, name, "metadata.json"), []byte(metadata), 0o644)).To(Succeed())
			}
			Expect(os.WriteFile(filepath.Join(dir, "cpu-bonsai", "run.sh"), []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		}

		It("installs llama-cpp in its place, also next to an installed one", func() {
			leaveInstalled()
			Expect(InstallBackendFromGallery(context.Background(), galleries, state, ml, "bonsai", nil, false, false)).To(Succeed())
			Expect(dirs()).To(ConsistOf("bonsai", "cpu-bonsai", "llama-cpp", "cpu-llama-cpp"))
		})

		It("deletes the installed one and keeps llama-cpp", func() {
			Expect(install("llama-cpp")).To(Succeed())
			leaveInstalled()
			Expect(DeleteBackendFromSystem(state, "bonsai")).To(Succeed())
			Expect(dirs()).To(ConsistOf("llama-cpp", "cpu-llama-cpp"))
		})

		It("does not delete llama-cpp when no bonsai backend is installed", func() {
			Expect(install("llama-cpp")).To(Succeed())
			Expect(DeleteBackendFromSystem(state, "bonsai")).To(MatchError(ErrBackendNotFound))
			Expect(dirs()).To(ConsistOf("llama-cpp", "cpu-llama-cpp"))
		})

		It("does not upgrade llama-cpp in its place", func() {
			Expect(install("llama-cpp")).To(Succeed())
			leaveInstalled()
			Expect(UpgradeBackend(context.Background(), state, ml, galleries, "bonsai", nil, false)).ToNot(Succeed())
			Expect(dirs()).To(ConsistOf("bonsai", "cpu-bonsai", "llama-cpp", "cpu-llama-cpp"))
		})

		It("is not used by a model that names it", func() {
			Expect(install("llama-cpp")).To(Succeed())
			leaveInstalled()
			backends, err := ListSystemBackends(state)
			Expect(err).ToNot(HaveOccurred())
			var cfg config.ModelConfig
			Expect(yaml.Unmarshal([]byte("name: m\nbackend: bonsai\n"), &cfg)).To(Succeed())
			used, ok := backends.Get(cfg.Backend)
			Expect(ok).To(BeTrue())
			Expect(filepath.Base(filepath.Dir(used.RunFile))).To(Equal("cpu-llama-cpp"))
		})
	})
})
