package utils_test

import (
	"encoding/base64"

	. "github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("utils/base64 tests", func() {
	DescribeTable("returns the payload of a data URI",
		func(input, want string) {
			b64, err := GetContentURIAsBase64(input)
			Expect(err).ToNot(HaveOccurred())
			Expect(b64).To(Equal(want))
		},
		Entry("jpeg", "data:image/jpeg;base64,/9j/4AAQ", "/9j/4AAQ"),
		Entry("png", "data:image/png;base64,iVBORw0KGgo=", "iVBORw0KGgo="),
		// Browser MediaRecorder produces data URIs with MIME parameters.
		Entry("MIME parameters", "data:audio/webm;codecs=opus;base64,GkXfow==", "GkXfow=="),
		Entry("no padding", "data:image/png;base64,iVBORw0KGgo", "iVBORw0KGgo="),
		Entry("line breaks", "data:image/png;base64,iVBO\r\nRw0K\nGgo=\n", "iVBORw0KGgo="),
		Entry("spaces", "data:image/png;base64, iVBO Rw0KGgo=", "iVBORw0KGgo="),
		Entry("URL-safe alphabet", "data:application/octet-stream;base64,-_-_", "+/+/"),
		Entry("percent-encoding", "data:image/png;base64,iVBORw0KGgo%3D", "iVBORw0KGgo="),
	)

	DescribeTable("refuses a data URI whose payload is not base64 media",
		func(payload string) {
			b64, err := GetContentURIAsBase64("data:image/png;base64," + payload)
			Expect(err).To(MatchError(ErrInvalidBase64))
			Expect(b64).To(BeEmpty())
		},
		Entry("empty", ""),
		Entry("other characters", "/data/some-file.txt"),
		Entry("impossible length", "AAAAA"),
		Entry("padding in the middle", "AA==AAAA"),
		// The slash belongs to the alphabet: these decode without an error.
		Entry("path of 12 characters", "/srv/data/ab"),
		Entry("path without padding", "/srv/data/a"),
		Entry("URL-safe spelling of a path", "_srv_data_ab"),
		Entry("path with a line break", "/srv/\ndata/ab"),
		Entry("percent-encoded path", "%2Fsrv%2Fdata%2Fab"),
	)

	It("lets a long payload of any format start with a slash", func() {
		in := base64.StdEncoding.EncodeToString(append([]byte{0xfd, 0xfb, 0x90}, make([]byte, 6000)...))
		b64, err := GetContentURIAsBase64("data:application/octet-stream;base64," + in)
		Expect(err).ToNot(HaveOccurred())
		Expect(b64).To(Equal(in))
	})

	DescribeTable("puts an empty ID3 tag before raw audio, whose base64 starts with a slash",
		func(size int, header ...byte) {
			clip := append(header, make([]byte, size)...)
			encoded := base64.StdEncoding.EncodeToString(clip)
			Expect(encoded).To(HavePrefix("/"))
			b64, err := GetContentURIAsBase64("data:audio/mpeg;base64," + encoded)
			Expect(err).ToNot(HaveOccurred())
			data, err := base64.StdEncoding.DecodeString(b64)
			Expect(err).ToNot(HaveOccurred())
			Expect(data).To(Equal(append([]byte("ID3\x03\x00\x00\x00\x00\x00\x02\x00\x00"), clip...)))
		},
		Entry("short MP3", 300, byte(0xff), byte(0xfb), byte(0x90)),
		Entry("long MP3", 6000, byte(0xff), byte(0xfb), byte(0x90)),
		Entry("MPEG-2 MP3", 300, byte(0xff), byte(0xf3), byte(0x40)),
		Entry("MPEG-2.5 MP3", 300, byte(0xff), byte(0xe3), byte(0x40)),
		Entry("short AAC", 300, byte(0xff), byte(0xf1), byte(0x50)),
		Entry("MPEG-2 AAC", 300, byte(0xff), byte(0xf9), byte(0x50)),
	)

	It("accepts inline base64 with and without a data URI prefix", func() {
		for _, in := range []string{"UklGRg==", "data:audio/wav;base64,UklGRg=="} {
			b64, err := NormalizeInlineBase64(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(b64).To(Equal("UklGRg=="))
		}
	})

	It("GetImageURLAsBase64 returns an error for bogus data", func() {
		input := "FOO"
		b64, err := GetContentURIAsBase64(input)
		Expect(b64).To(Equal(""))
		Expect(err).ToNot(BeNil())
		Expect(err).To(MatchError("not valid base64 data type string"))
	})
	// The http(s) download branch is exercised hermetically in
	// base64_internal_test.go (white-box, no external network).
})
