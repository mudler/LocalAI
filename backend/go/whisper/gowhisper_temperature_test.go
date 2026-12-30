package main

import (
	"context"
	"unsafe"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("temperature", func() {
	var got []float32

	BeforeEach(func() {
		got = nil
		orig := CppTranscribe
		CppTranscribe = func(_ uint32, _ string, _ bool, _ bool, _ []float32, _ uintptr, segsOutLen unsafe.Pointer, _ string, temperature float32) int {
			got = append(got, temperature)
			*(*uintptr)(segsOutLen) = 0
			return 0
		}
		origCb := CppSetNewSegmentCallback
		CppSetNewSegmentCallback = func(uintptr, uintptr) {}
		DeferCleanup(func() {
			CppTranscribe = orig
			CppSetNewSegmentCallback = origCb
		})
	})

	It("passes the request temperature to whisper.cpp", func() {
		w := &Whisper{}
		req := &pb.TranscriptRequest{Dst: speechAfterSilence("", 1), Language: "en", Temperature: 0.4}

		_, err := w.AudioTranscription(context.Background(), req)
		Expect(err).ToNot(HaveOccurred())

		results := make(chan *pb.TranscriptStreamResponse, 8)
		Expect(w.AudioTranscriptionStream(context.Background(), req, results)).To(Succeed())

		Expect(got).To(Equal([]float32{0.4, 0.4}))
	})
})
