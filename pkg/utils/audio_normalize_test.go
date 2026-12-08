package utils_test

import (
	"bytes"
	"encoding/base64"
	"os"

	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("NormalizeAudioBase64", func() {
	It("transcodes Ogg Opus to WAV", func() {
		if _, err := FFmpegPath(); err != nil {
			Skip("ffmpeg not available")
		}
		ogg, err := os.ReadFile("testdata/tiny_opus.ogg")
		Expect(err).NotTo(HaveOccurred())
		Expect(ogg[:4]).To(Equal([]byte("OggS")))

		out, err := NormalizeAudioBase64(base64.StdEncoding.EncodeToString(ogg))
		Expect(err).NotTo(HaveOccurred())
		raw, err := base64.StdEncoding.DecodeString(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(bytes.HasPrefix(raw, []byte("RIFF"))).To(BeTrue())
		Expect(raw[8:12]).To(Equal([]byte("WAVE")))
	})

	It("leaves WAV and FLAC untouched", func() {
		for _, magic := range [][]byte{[]byte("RIFF\x00\x00\x00\x00WAVEfmt "), []byte("fLaC\x00\x00")} {
			in := base64.StdEncoding.EncodeToString(magic)
			out, err := NormalizeAudioBase64(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(Equal(in))
		}
	})

	It("does not pass AAC ADTS through as MP3", func() {
		if _, err := FFmpegPath(); err != nil {
			Skip("ffmpeg not available")
		}
		in := base64.StdEncoding.EncodeToString([]byte{0xFF, 0xF1, 0x50, 0x80, 0x00, 0x1F, 0xFC})
		out, err := NormalizeAudioBase64(in)
		// Garbage ADTS fails in ffmpeg; the point is that it was sent there.
		if err == nil {
			Expect(out).NotTo(Equal(in))
		}
	})
})
