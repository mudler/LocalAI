package main

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("AudioTranscription word speakers", func() {
	var up *fakeUpstream

	BeforeEach(func() {
		up = newFakeUpstream()
		DeferCleanup(up.Close)
	})

	It("keeps the speaker of each word from a diarized upstream", func() {
		p := loadProxy(up, nil)
		up.replyJSON("/v1/audio/transcriptions", map[string]any{
			"text": "hi there", "language": "en", "duration": 2.0,
			"segments": []any{map[string]any{
				"id": 0, "start": 0.0, "end": 2.0, "text": "hi there", "speaker": "0",
				"words": []any{
					map[string]any{"start": 0.0, "end": 0.5, "text": "hi", "speaker": "0"},
					map[string]any{"start": 1.0, "end": 1.5, "text": "there", "speaker": "1"},
				},
			}},
		})

		res, err := p.AudioTranscription(context.Background(), &pb.TranscriptRequest{
			Dst: writeInput("talk.wav", "RIFF-talk"), Diarize: true,
			TimestampGranularities: []string{"word"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Segments).To(HaveLen(1))
		words := res.Segments[0].Words
		Expect(words).To(HaveLen(2))
		Expect(words[0].Speaker).To(Equal("0"))
		Expect(words[1].Speaker).To(Equal("1"))
	})
})
