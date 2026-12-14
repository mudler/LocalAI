package application

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("the generated content directory of the storage reclaim", func() {
	var (
		root string
		cfg  *config.ApplicationConfig
	)

	BeforeEach(func() {
		root = GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(filepath.Join(root, "models")))
		Expect(err).ToNot(HaveOccurred())
		cfg = &config.ApplicationConfig{
			SystemState:       state,
			DataPath:          filepath.Join(root, "data"),
			UploadDir:         filepath.Join(root, "uploads"),
			DynamicConfigsDir: filepath.Join(root, "configuration"),
		}
	})

	It("accepts a directory of its own", func() {
		Expect(checkGeneratedDir(cfg, filepath.Join(root, "generated"))).To(Succeed())
	})

	DescribeTable("refuses a directory that overlaps another one",
		func(dir func() string, what string) {
			Expect(checkGeneratedDir(cfg, dir())).To(MatchError(ContainSubstring(what)))
		},
		Entry("the parent of everything", func() string { return root }, "contains"),
		Entry("the models path", func() string { return filepath.Join(root, "models") }, "models path"),
		Entry("a folder in the models path", func() string { return filepath.Join(root, "models", "out") }, "models path"),
		Entry("the data path", func() string { return filepath.Join(root, "data") }, "data path"),
		Entry("the upload directory", func() string { return filepath.Join(root, "uploads") }, "upload directory"),
		Entry("the configuration directory", func() string { return filepath.Join(root, "configuration") }, "configuration directory"),
		Entry("the file system root", func() string { return string(os.PathSeparator) }, "the directory"),
	)

	It("refuses the home directory", func() {
		home, err := os.UserHomeDir()
		Expect(err).ToNot(HaveOccurred())
		Expect(checkGeneratedDir(cfg, home)).To(HaveOccurred())
	})
})
