// SPDX-License-Identifier: MIT
package main

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The cache folders of the data directory", func() {
	It("are the folders the manifest declares in data.cache", func() {
		raw, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Data.CachePaths()).To(ConsistOf(cacheDirs))
	})

	It("leave the guest images in the backup", func() {
		Expect(cacheDirs).NotTo(ContainElement(imagesDir))
	})

	It("installs runsc again into the empty folder a restore gives back", func() {
		src, pin := pack("runsc-binary")
		dst := filepath.Join(GinkgoT().TempDir(), runscDir)
		Expect(os.Mkdir(dst, 0o700)).To(Succeed())
		got, err := installRunsc(src, dst, runtime.GOARCH, map[string]string{runtime.GOARCH: pin})
		Expect(err).NotTo(HaveOccurred())
		b, err := os.ReadFile(got)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal("runsc-binary"))
	})
})
