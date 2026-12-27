package localai

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Depth dst confinement", func() {
	var gen, root string

	BeforeEach(func() {
		d, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		gen = filepath.Join(d, "generated")
		root = filepath.Join(gen, depthExportSubdir)
	})

	It("refuses a dst outside the output directory", func() {
		outside := GinkgoT().TempDir()
		for _, dst := range []string{
			"../../etc",
			"..",
			"a/../../b",
			"/tmp/x",
			"/",
			outside,
			filepath.Join(root, "..", "sibling"),
			"bad\x00name",
		} {
			_, err := resolveDepthDst(gen, dst, true)
			Expect(err).To(HaveOccurred(), "dst %q", dst)
		}
	})

	It("refuses a symlink that leads out of the output directory", func() {
		outside := GinkgoT().TempDir()
		Expect(os.MkdirAll(root, 0o750)).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(root, "link"))).To(Succeed())
		Expect(os.Symlink(filepath.Join(outside, "missing"), filepath.Join(root, "dangling"))).To(Succeed())

		for _, dst := range []string{"link", "link/sub", filepath.Join(root, "link", "sub"), "dangling", "dangling/sub"} {
			_, err := resolveDepthDst(gen, dst, true)
			Expect(err).To(HaveOccurred(), "dst %q", dst)
		}
		Expect(outside).To(BeADirectory())
		entries, err := os.ReadDir(outside)
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})

	It("accepts a dst inside the output directory", func() {
		got, err := resolveDepthDst(gen, "scene1/out", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(root, "scene1", "out")))

		got, err = resolveDepthDst(gen, filepath.Join(root, "abs"), true)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(root, "abs")))

		got, err = resolveDepthDst(gen, "a/../b", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(root, "b")))
	})

	It("accepts a symlink that stays inside the output directory", func() {
		Expect(os.MkdirAll(filepath.Join(root, "real"), 0o750)).To(Succeed())
		Expect(os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "alias"))).To(Succeed())
		got, err := resolveDepthDst(gen, "alias/x", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(root, "real", "x")))
	})

	It("gives exports a fresh directory under the root when dst is empty", func() {
		got, err := resolveDepthDst(gen, "", true)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeADirectory())
		Expect(filepath.Dir(got)).To(Equal(root))

		got, err = resolveDepthDst(gen, "", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeEmpty())
	})

	It("refuses any dst when no output directory is configured", func() {
		_, err := resolveDepthDst("", "x", true)
		Expect(err).To(HaveOccurred())
		_, err = resolveDepthDst("", "", true)
		Expect(err).To(HaveOccurred())
		got, err := resolveDepthDst("", "", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeEmpty())
	})
})
