package main

import (
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("Files named by a request", func() {
	var (
		sd      *SDGGML
		prompts []string
	)

	BeforeEach(func() {
		a, b, c, d, e, f := VidGenParamsNew, VidGenParamsSetPrompts, VidGenParamsSetDimensions, VidGenParamsSetSeed, VidGenParamsSetVideoFrames, GenVideo
		DeferCleanup(func() {
			VidGenParamsNew, VidGenParamsSetPrompts, VidGenParamsSetDimensions, VidGenParamsSetSeed, VidGenParamsSetVideoFrames, GenVideo = a, b, c, d, e, f
		})
		prompts = nil
		VidGenParamsNew = func() uintptr { return 1 }
		VidGenParamsSetPrompts = func(_ uintptr, p, _ string) { prompts = append(prompts, p) }
		VidGenParamsSetDimensions = func(uintptr, int, int) {}
		VidGenParamsSetSeed = func(uintptr, int64) {}
		VidGenParamsSetVideoFrames = func(uintptr, int) {}
		GenVideo = func(uintptr, int, string, float32, int, string, string, string, string, string) int { return 0 }
		sd = &SDGGML{}
	})

	refused := func(err error) {
		GinkgoHelper()
		Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "%v", err)
		Expect(prompts).To(BeEmpty())
	}

	It("points params.ref_image and params.ref_video to the reference fields", func() {
		for _, key := range []string{"ref_image", "ref_video"} {
			err := sd.GenerateVideo(&pb.GenerateVideoRequest{Dst: "o.mp4", Prompt: "x", Params: map[string]string{key: "a", "other": "1"}})
			refused(err)
			Expect(err).To(MatchError(ContainSubstring("use " + key + "s")))
		}
	})
})
