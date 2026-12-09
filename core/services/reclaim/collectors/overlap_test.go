package collectors_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim/collectors"
)

var _ = Describe("CheckNoOverlap", func() {
	var root string

	BeforeEach(func() { root = GinkgoT().TempDir() })

	It("accepts a directory of its own", func() {
		err := collectors.CheckNoOverlap(filepath.Join(root, "generated"),
			collectors.Reserved{Name: "models path", Path: filepath.Join(root, "models")})
		Expect(err).ToNot(HaveOccurred())
	})

	It("refuses the same directory, a parent and a child", func() {
		models := filepath.Join(root, "data", "models")
		reserved := collectors.Reserved{Name: "models path", Path: models}
		Expect(collectors.CheckNoOverlap(models, reserved)).To(MatchError(ContainSubstring("models path")))
		Expect(collectors.CheckNoOverlap(filepath.Join(root, "data"), reserved)).To(MatchError(ContainSubstring("contains")))
		Expect(collectors.CheckNoOverlap(filepath.Join(models, "out"), reserved)).To(MatchError(ContainSubstring("inside")))
	})

	It("does not read a sibling with the same prefix as an overlap", func() {
		err := collectors.CheckNoOverlap(filepath.Join(root, "models-out"),
			collectors.Reserved{Name: "models path", Path: filepath.Join(root, "models")})
		Expect(err).ToNot(HaveOccurred())
	})

	It("sees through a symbolic link", func() {
		models := filepath.Join(root, "models")
		Expect(os.MkdirAll(models, 0o755)).To(Succeed())
		link := filepath.Join(root, "gen")
		Expect(os.Symlink(models, link)).To(Succeed())
		Expect(collectors.CheckNoOverlap(link, collectors.Reserved{Name: "models path", Path: models})).To(HaveOccurred())
		// A directory below the link, not created yet, is the models directory too.
		Expect(collectors.CheckNoOverlap(filepath.Join(link, "new"), collectors.Reserved{Name: "models path", Path: models})).To(HaveOccurred())
	})

	It("lets a directory lie inside the home directory or the root, but not be or hold them", func() {
		home := filepath.Join(root, "home")
		res := []collectors.Reserved{{Name: "home directory", Path: home, OuterOK: true}, {Name: "file system root", Path: "/", OuterOK: true}}
		Expect(collectors.CheckNoOverlap(filepath.Join(home, "generated"), res...)).To(Succeed())
		Expect(collectors.CheckNoOverlap(home, res...)).To(HaveOccurred())
		Expect(collectors.CheckNoOverlap(root, res...)).To(HaveOccurred())
		Expect(collectors.CheckNoOverlap("/", res...)).To(HaveOccurred())
	})

	It("ignores entries with no path", func() {
		Expect(collectors.CheckNoOverlap(root, collectors.Reserved{Name: "data path"})).To(Succeed())
	})

	It("is the reason to refuse a generated directory that holds the models", func() {
		// The case of the security review: the generated directory is the
		// parent of the models directory, and a collector over it would
		// delete old weights.
		data := root
		Expect(os.MkdirAll(filepath.Join(data, "models"), 0o755)).To(Succeed())
		old := filepath.Join(data, "models", "weights.gguf")
		Expect(os.WriteFile(old, []byte("x"), 0o644)).To(Succeed())
		when := time.Now().Add(-90 * 24 * time.Hour)
		Expect(os.Chtimes(old, when, when)).To(Succeed())

		dirs := collectors.GeneratedDirs(data)
		Expect(collectors.CheckNoOverlap(dirs[0], collectors.Reserved{Name: "models path", Path: filepath.Join(data, "models")})).To(HaveOccurred())

		// What the check protects against: without it the collector lists the file.
		items, err := collectors.NewOutputs(dirs).Items(context.Background())
		Expect(err).ToNot(HaveOccurred())
		var listed []string
		for _, it := range items {
			if !it.Protected {
				listed = append(listed, it.ID)
			}
		}
		Expect(listed).To(ContainElement(old))
	})
})
