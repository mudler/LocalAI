package main

import (
	"encoding/base64"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("materializeImage", func() {
	It("decodes base64, with or without a data URI prefix", func() {
		payload := base64.StdEncoding.EncodeToString([]byte("pixels"))
		for _, src := range []string{payload, "data:image/png;base64," + payload} {
			path, cleanup, err := materializeImage(src)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.ReadFile(path)).To(Equal([]byte("pixels")))
			cleanup()
			Expect(path).NotTo(BeAnExistingFile())
		}
	})

	It("does not read the payload as the path of a file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "fixture.bin")
		Expect(os.WriteFile(path, []byte("x"), 0o600)).To(Succeed())
		_, _, err := materializeImage(path)
		Expect(err).To(HaveOccurred())
	})
})
