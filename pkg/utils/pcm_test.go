package utils_test

import (
	"path/filepath"

	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ReadMono16kFloat32", func() {
	It("decodes a 16 kHz mono WAV without ffmpeg", func() {
		path := filepath.Join(GinkgoT().TempDir(), "tone.wav")
		generateTestWav(path, 16000, 1, 160)

		samples, err := ReadMono16kFloat32(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(samples).To(HaveLen(160))
		// generateTestWav writes int16(1000) at index 1. go-audio scales 16-bit
		// samples by 1/32768.
		Expect(samples[1]).To(BeNumerically("~", float32(1000)/32768, 1e-6))
	})

	It("returns the sample array unchanged when there is no path", func() {
		audio := []float32{0.25, -0.5}
		got, err := SamplesFromRequest("", audio)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(audio))
	})

	It("fails when the file is missing", func() {
		_, err := ReadMono16kFloat32(filepath.Join(GinkgoT().TempDir(), "missing.wav"))
		Expect(err).To(HaveOccurred())
	})
})
