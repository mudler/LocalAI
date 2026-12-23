package main

import (
	"context"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/go-audio/audio"
	"github.com/go-audio/wav"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// writeSilence writes a short 16 kHz mono PCM16 WAV, the format AudioToWav
// passes through without ffmpeg.
func writeSilence(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	enc := wav.NewEncoder(f, 16000, 16, 1, 1)
	if err := enc.Write(&audio.IntBuffer{
		Format:         &audio.Format{NumChannels: 1, SampleRate: 16000},
		Data:           make([]int, 1600),
		SourceBitDepth: 16,
	}); err != nil {
		return err
	}
	return enc.Close()
}

// stubEngine replaces the C functions a transcription uses with a fixed result
// of one segment per speaker label.
func stubEngine(labels []string) {
	transcribe, text, start, end, speaker, words, parakeetWords, abort := CppTranscribe, CppGetSegmentText,
		CppGetSegmentStart, CppGetSegmentEnd, CppGetSegmentSpeaker, CppGetWordCount, CppGetParakeetWordCount, CppSetAbort
	DeferCleanup(func() {
		CppTranscribe, CppGetSegmentText, CppGetSegmentStart, CppGetSegmentEnd, CppGetSegmentSpeaker,
			CppGetWordCount, CppGetParakeetWordCount, CppSetAbort = transcribe, text, start, end, speaker, words, parakeetWords, abort
	})
	CppTranscribe = func(_ uint32, _ string, _ bool, _ bool, _ []float32, _ uintptr, segsOutLen unsafe.Pointer, _ string) int {
		*(*uintptr)(segsOutLen) = uintptr(len(labels))
		return 0
	}
	CppGetSegmentText = func(int) string { return "hello" }
	CppGetSegmentStart = func(i int) int64 { return int64(i) * 100 }
	CppGetSegmentEnd = func(i int) int64 { return int64(i)*100 + 100 }
	CppGetSegmentSpeaker = func(i int) string { return labels[i] }
	CppGetWordCount = func(int) int { return 0 }
	CppGetParakeetWordCount = func() int { return 0 }
	CppSetAbort = func(int) {}
}

func speakersOf(segments []*pb.TranscriptSegment) []string {
	out := []string{}
	for _, s := range segments {
		out = append(out, s.GetSpeaker())
	}
	return out
}

var _ = Describe("Speaker labels", func() {
	DescribeTable("speakerLabel",
		func(raw, want string) { Expect(speakerLabel(raw)).To(Equal(want)) },
		Entry("first speaker", "(Speaker 0) ", "0"),
		Entry("two digits", "(Speaker 12) ", "12"),
		Entry("no label", "", ""),
		Entry("another form", " Alice ", "Alice"),
		Entry("unclosed", "(Speaker 1", "(Speaker 1"),
	)

	It("reports the native labels on the segments and keeps them out of the text", func() {
		stubEngine([]string{"(Speaker 0) ", "(Speaker 1) ", ""})
		clip := filepath.Join(GinkgoT().TempDir(), "clip.wav")
		Expect(writeSilence(clip)).To(Succeed())

		res, err := (&CrispASR{}).AudioTranscription(context.Background(), &pb.TranscriptRequest{Dst: clip})
		Expect(err).ToNot(HaveOccurred())
		Expect(speakersOf(res.Segments)).To(Equal([]string{"0", "1", ""}))
		Expect(res.Text).To(Equal("hello hello hello"))
	})

	It("reports the native labels in the final result of a stream", func() {
		stubEngine([]string{"(Speaker 0) ", "(Speaker 1) ", ""})
		clip := filepath.Join(GinkgoT().TempDir(), "clip.wav")
		Expect(writeSilence(clip)).To(Succeed())

		results := make(chan *pb.TranscriptStreamResponse, 8)
		Expect((&CrispASR{}).AudioTranscriptionStream(context.Background(), &pb.TranscriptRequest{Dst: clip}, results)).To(Succeed())
		var final *pb.TranscriptResult
		for chunk := range results {
			if r := chunk.GetFinalResult(); r != nil {
				final = r
			}
		}
		Expect(final).ToNot(BeNil())
		Expect(speakersOf(final.Segments)).To(Equal([]string{"0", "1", ""}))
	})
})
