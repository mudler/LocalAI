package main

import (
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("runExports dst", func() {
	It("refuses a relative dst without touching the filesystem", func() {
		wd := GinkgoT().TempDir()
		prev, err := os.Getwd()
		Expect(err).ToNot(HaveOccurred())
		Expect(os.Chdir(wd)).To(Succeed())
		DeferCleanup(func() { _ = os.Chdir(prev) })

		r := &DepthAnythingCpp{}
		_, err = r.runExports("img.png", "rel/out", []string{"glb", "colmap"})
		Expect(err).To(HaveOccurred())
		entries, err := os.ReadDir(wd)
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})
})
