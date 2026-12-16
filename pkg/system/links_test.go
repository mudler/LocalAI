package system

import (
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ResolveLinks", func() {
	// realTemp resolves the temporary folder itself: on macOS it lies behind
	// the /var link.
	realTemp := func() string {
		dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		return dir
	}

	It("leaves a path with no link as it is", func() {
		dir := realTemp()
		got, err := ResolveLinks(filepath.Join(dir, "data", "addons"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(dir, "data", "addons")))
	})

	It("resolves a link above a folder that does not exist yet", func() {
		if runtime.GOOS == "windows" {
			Skip("symbolic links need extra rights on Windows")
		}
		// The layout of a Fedora Atomic desktop: /home links to /var/home.
		dir := realTemp()
		Expect(os.MkdirAll(filepath.Join(dir, "var", "home", "user"), 0o755)).To(Succeed())
		Expect(os.Symlink(filepath.Join("var", "home"), filepath.Join(dir, "home"))).To(Succeed())

		got, err := ResolveLinks(filepath.Join(dir, "home", "user", ".localai", "data", "addons"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(dir, "var", "home", "user", ".localai", "data", "addons")))
		Expect(filepath.Join(dir, "var", "home", "user", ".localai")).NotTo(BeADirectory())
	})

	It("resolves a link at the end of a path that exists", func() {
		if runtime.GOOS == "windows" {
			Skip("symbolic links need extra rights on Windows")
		}
		dir := realTemp()
		Expect(os.Mkdir(filepath.Join(dir, "real"), 0o755)).To(Succeed())
		Expect(os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link"))).To(Succeed())

		got, err := ResolveLinks(filepath.Join(dir, "link"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(filepath.Join(dir, "real")))
	})

	It("makes a relative path absolute", func() {
		got, err := ResolveLinks(filepath.Join("data", "addons"))
		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.IsAbs(got)).To(BeTrue())
		Expect(got).To(HaveSuffix(filepath.Join("data", "addons")))
	})
})
