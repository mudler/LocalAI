package modeladmin

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/gallery"
)

var _ = Describe("OriginalConfig", func() {
	const installed = "backend: llama-cpp\ncontext_size: 4096\nname: m\nparameters:\n  model: m.gguf\n  temperature: 0.2\npinned: false\n"

	var (
		svc *ConfigService
		dir string
		ctx context.Context
	)

	BeforeEach(func() {
		svc, dir = newTestService()
		ctx = context.Background()
	})

	onDisk := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name+".yaml"))
		Expect(err).ToNot(HaveOccurred())
		return data
	}

	It("gives back what the install wrote, with the current name and operator state, once saved", func() {
		writeModelYAML(svc, dir, "m", map[string]any{"backend": "llama-cpp"})
		Expect(gallery.WriteSidecar(dir, "m", &gallery.ModelConfig{
			Name: "m", Version: gallery.SidecarVersion,
			Origin: &gallery.Origin{EntryName: "m", ConfigYAML: installed},
		})).To(Succeed())
		// Renamed, one key changed, one added, one removed, pinned and disabled.
		_, err := svc.EditYAML(ctx, "m", []byte("name: renamed\nbackend: llama-cpp\ncontext_size: 1\nthreads: 3\nparameters:\n  model: m.gguf\npinned: true\ndisabled: true\n"))
		Expect(err).ToNot(HaveOccurred())

		original, missing := OriginalConfig(dir, "renamed", onDisk("renamed"))
		Expect(missing).To(BeEmpty())
		_, err = svc.EditYAML(ctx, "renamed", original)
		Expect(err).ToNot(HaveOccurred())

		var got map[string]any
		Expect(yaml.Unmarshal(onDisk("renamed"), &got)).To(Succeed())
		Expect(got).To(Equal(map[string]any{
			"name": "renamed", "backend": "llama-cpp", "context_size": 4096,
			"parameters": map[string]any{"model": "m.gguf", "temperature": 0.2},
			"pinned":     true, "disabled": true,
		}))
	})

	It("drops an operator state that the config on disk does not have", func() {
		Expect(gallery.WriteSidecar(dir, "m", &gallery.ModelConfig{
			Origin: &gallery.Origin{ConfigYAML: "name: m\npinned: true\n"},
		})).To(Succeed())
		original, missing := OriginalConfig(dir, "m", []byte("name: m\n"))
		Expect(missing).To(BeEmpty())
		Expect(string(original)).To(Equal("name: m\n"))
	})

	DescribeTable("says why there is no original",
		func(sidecar, want string) {
			if sidecar != "" {
				Expect(os.WriteFile(gallery.SidecarPath(dir, "m"), []byte(sidecar), 0o644)).To(Succeed())
			}
			original, missing := OriginalConfig(dir, "m", []byte("name: m\n"))
			Expect(original).To(BeNil())
			Expect(missing).To(Equal(want))
		},
		Entry("no gallery file", "", OriginalNoRecord),
		Entry("a gallery file of an import", "version: 2\nname: m\n", OriginalNoRecord),
		Entry("a gallery file of an earlier release", "name: m\nfiles: []\n", OriginalNoCopy),
		Entry("an origin without a copy of the config", "version: 2\nname: m\norigin:\n  entry_name: m\n", OriginalNoCopy),
		Entry("a gallery file that does not parse", "name: [\n", OriginalUnreadable),
		Entry("a copy that is not a config", "version: 2\norigin:\n  config_yaml: just text\n", OriginalUnreadable),
	)
})
