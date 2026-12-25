package utils_test

import (
	"os"
	"path/filepath"

	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("utils/ffmpeg AudioConvert", func() {
	var src string

	BeforeEach(func() {
		src = filepath.Join(GinkgoT().TempDir(), "input.wav")
		generateTestWav(src, 16000, 1, 1600)
	})

	It("keeps the WAV when no format is requested", func() {
		out, err := AudioConvert(src, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(src))
	})

	DescribeTable("converts to the requested format",
		func(format, ext string) {
			out, err := AudioConvert(src, format)
			Expect(err).NotTo(HaveOccurred())
			Expect(filepath.Ext(out)).To(Equal(ext))
			info, err := os.Stat(out)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Size()).To(BeNumerically(">", 0))
		},
		Entry("mp3", "mp3", ".mp3"),
		Entry("flac", "flac", ".flac"),
		Entry("opus", "opus", ".ogg"),
		Entry("ogg", "ogg", ".ogg"),
	)
})
