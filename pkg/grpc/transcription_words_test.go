package grpc

import (
	"context"

	"github.com/mudler/LocalAI/pkg/grpc/base"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type wordsBackend struct {
	base.SingleThread
}

func (*wordsBackend) AudioTranscription(context.Context, *pb.TranscriptRequest) (pb.TranscriptResult, error) {
	return pb.TranscriptResult{Segments: []*pb.TranscriptSegment{{
		Text:  "hello",
		Words: []*pb.TranscriptWord{{Start: 1, End: 2, Text: "hello", Confidence: 0.5}},
	}}}, nil
}

var _ = Describe("AudioTranscription words", func() {
	// The server copies the result field by field, so a new word field is lost
	// here unless the copy knows about it.
	It("keeps the word confidence of the backend", func() {
		Provide("test://transcription-words", &wordsBackend{})
		c := NewClient("test://transcription-words", true, nil, false)

		res, err := c.AudioTranscription(context.Background(), &pb.TranscriptRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Segments).To(HaveLen(1))
		Expect(res.Segments[0].Words).To(HaveLen(1))
		Expect(res.Segments[0].Words[0].Text).To(Equal("hello"))
		Expect(res.Segments[0].Words[0].Confidence).To(BeNumerically("==", 0.5))
	})
})
