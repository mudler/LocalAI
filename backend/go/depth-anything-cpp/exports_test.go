package main

import (
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("export directory", func() {
	It("refuses a relative one without touching the filesystem", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Chdir(dir)

		_, err := (&DepthAnythingCpp{}).runExports("image.png", "relative/out", []string{"glb", "colmap"})

		Expect(err).To(MatchError(ContainSubstring("absolute")))
		Expect(os.ReadDir(dir)).To(BeEmpty())
	})
})
