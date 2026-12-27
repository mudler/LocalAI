package utils_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("NormalizeAudioBase64", func() {
	fixture := func(name string) string {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		Expect(err).NotTo(HaveOccurred())
		return base64.StdEncoding.EncodeToString(data)
	}
	normalize := func(in string) (string, int64, error) {
		return NormalizeAudioBase64(context.Background(), in, MaxTranscodedAudioBytes)
	}

	DescribeTable("transcodes to WAV", func(name string) {
		if _, err := FFmpegPath(); err != nil {
			Skip("ffmpeg not available")
		}
		out, used, err := normalize(fixture(name))
		Expect(err).NotTo(HaveOccurred())
		Expect(used).To(BeNumerically(">", 0))
		raw, err := base64.StdEncoding.DecodeString(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(bytes.HasPrefix(raw, []byte("RIFF"))).To(BeTrue())
		Expect(raw[8:12]).To(Equal([]byte("WAVE")))
	},
		Entry("Ogg Opus", "tiny_opus.ogg"),
		// AAC ADTS shares the MPEG frame sync, so it must not pass as MP3.
		Entry("AAC ADTS", "tiny_aac.aac"),
	)

	It("rejects audio over the limit", func() {
		if _, err := FFmpegPath(); err != nil {
			Skip("ffmpeg not available")
		}
		_, _, err := NormalizeAudioBase64(context.Background(), fixture("tiny_aac.aac"), 100)
		Expect(err).To(MatchError(ErrAudioTooLong))
	})

	It("leaves other formats untouched", func() {
		for _, data := range []string{
			"RIFF\x00\x00\x00\x00WAVEfmt ",
			"fLaC\x00\x00",
			// Playlists and scripts must never reach ffmpeg.
			"#EXTM3U\nfile:///etc/passwd\n",
			"ffconcat version 1.0\nfile /etc/passwd\n",
		} {
			in := base64.StdEncoding.EncodeToString([]byte(data))
			out, used, err := normalize(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(Equal(in))
			Expect(used).To(BeZero())
		}
	})

	It("transcodes AAC that NormalizeBase64 tagged", func() {
		if _, err := FFmpegPath(); err != nil {
			Skip("ffmpeg not available")
		}
		tagged, err := NormalizeBase64(fixture("tiny_aac.aac"))
		Expect(err).NotTo(HaveOccurred())
		_, used, err := normalize(tagged)
		Expect(err).NotTo(HaveOccurred())
		Expect(used).To(BeNumerically(">", 0))
	})

	Describe("the ffmpeg run", func() {
		var argsFile string

		BeforeEach(func() {
			if runtime.GOOS == "windows" {
				Skip("the stand-in for ffmpeg is a shell script")
			}
			dir := GinkgoT().TempDir()
			argsFile = filepath.Join(dir, "args")
			script := filepath.Join(dir, "ffmpeg")
			Expect(os.WriteFile(script, []byte("#!/bin/sh\necho \"$*\" > '"+argsFile+"'\nexit 1\n"), 0o700)).To(Succeed())
			GinkgoT().Setenv(FFmpegPathEnv, script)
		})

		DescribeTable("names the demuxer and allows only local files", func(header, demuxer string) {
			_, _, err := normalize(base64.StdEncoding.EncodeToString([]byte(header)))
			Expect(err).To(HaveOccurred())
			args, err := os.ReadFile(argsFile)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(string(args))).To(ContainSubstring("-protocol_whitelist file -f " + demuxer + " -i "))
		},
			Entry("Ogg", "OggS\x00\x02", "ogg"),
			Entry("WebM", "\x1a\x45\xdf\xa3\x00", "matroska"),
			Entry("MP4", "\x00\x00\x00\x18ftypM4A ", "mov"),
			Entry("AAC", "\xff\xf1\x50\x80", "aac"),
			Entry("AAC with an empty ID3 tag", "ID3\x03\x00\x00\x00\x00\x00\x02\x00\x00\xff\xf1\x50\x80", "aac"),
		)

		It("does not start once the context has ended", func() {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, _, err := NormalizeAudioBase64(ctx, fixture("tiny_opus.ogg"), MaxTranscodedAudioBytes)
			Expect(err).To(MatchError(context.Canceled))
			Expect(argsFile).NotTo(BeAnExistingFile())
		})
	})
})
