package audio

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("NormalizeAudioFile", func() {
	It("reports audio/aac for an ADTS AAC file", func() {
		// /v1/audio/speech with response_format=aac converts to an ADTS .aac
		// file, which tag.Identify cannot recognise, so the content type comes
		// from the extension alone.
		path := filepath.Join(GinkgoT().TempDir(), "speech.aac")
		Expect(os.WriteFile(path, []byte{0xff, 0xf1, 0x50, 0x80, 0x02, 0x1f, 0xfc, 0x21, 0x00, 0x49, 0x90, 0x02}, 0o600)).To(Succeed())

		finalPath, contentType := NormalizeAudioFile(path)
		Expect(finalPath).To(Equal(path))
		Expect(contentType).To(Equal("audio/aac"))
	})

	It("maps the .aac extension to audio/aac", func() {
		Expect(ContentTypeFromExtension("out.aac")).To(Equal("audio/aac"))
		Expect(ContentTypeFromExtension("OUT.AAC")).To(Equal("audio/aac"))
	})
})
