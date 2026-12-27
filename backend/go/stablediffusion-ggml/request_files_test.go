package main

import (
	"context"
	"os"
	"path/filepath"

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
		a, b, c, d, e, f, g := VidGenParamsNew, VidGenParamsSetPrompts, VidGenParamsSetDimensions, VidGenParamsSetSeed, VidGenParamsSetVideoFrames, GenVideo, ImgGenParamsNew
		DeferCleanup(func() {
			VidGenParamsNew, VidGenParamsSetPrompts, VidGenParamsSetDimensions, VidGenParamsSetSeed, VidGenParamsSetVideoFrames, GenVideo, ImgGenParamsNew = a, b, c, d, e, f, g
		})
		prompts = nil
		VidGenParamsNew = func() uintptr { return 1 }
		VidGenParamsSetPrompts = func(_ uintptr, p, _ string) { prompts = append(prompts, p) }
		VidGenParamsSetDimensions = func(uintptr, int, int) {}
		VidGenParamsSetSeed = func(uintptr, int64) {}
		VidGenParamsSetVideoFrames = func(uintptr, int) {}
		GenVideo = func(uintptr, int, string, float32, int, string, string, string, string, string) int { return 0 }
		ImgGenParamsNew = func() uintptr { panic("the native call must not run") }
		sd = &SDGGML{}
	})

	refused := func(err error) {
		GinkgoHelper()
		Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "%v", err)
		Expect(prompts).To(BeEmpty())
	}

	DescribeTable("refuses the marker in a prompt and in a negative prompt",
		func(marker string) {
			refused(sd.GenerateVideo(&pb.GenerateVideoRequest{Dst: "o.mp4", Prompt: marker}))
			refused(sd.GenerateVideo(&pb.GenerateVideoRequest{Dst: "o.mp4", Prompt: "x", NegativePrompt: marker}))
			refused(sd.GenerateImage(context.Background(), &pb.GenerateImageRequest{Dst: "o.png", PositivePrompt: marker}))
			refused(sd.GenerateImage(context.Background(), &pb.GenerateImageRequest{Dst: "o.png", PositivePrompt: "x", NegativePrompt: marker}))
		},
		Entry("absolute LoRA", "<lora:/srv/l.safetensors:1>"),
		Entry("LoRA in a parent directory", "<lora:../l:1>"),
		Entry("image", "<image:a.png>"),
		Entry("embedding", "<embedding:a.pt>"),
	)

	It("passes a relative LoRA on", func() {
		Expect(sd.GenerateVideo(&pb.GenerateVideoRequest{Dst: "o.mp4", Prompt: "x <lora:style:0.8>"})).To(Succeed())
		Expect(prompts).To(Equal([]string{"x <lora:style:0.8>"}))
	})

	It("points params.ref_image and params.ref_video to the reference fields", func() {
		for _, key := range []string{"ref_image", "ref_video"} {
			err := sd.GenerateVideo(&pb.GenerateVideoRequest{Dst: "o.mp4", Prompt: "x", Params: map[string]string{key: "a", "other": "1"}})
			refused(err)
			Expect(err).To(MatchError(ContainSubstring("use " + key + "s")))
		}
	})

	It("takes the LoRA directory of the model configuration, absolute too", func() {
		models, loras := GinkgoT().TempDir(), GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(loras, "a.safetensors"), nil, 0o600)).To(Succeed())
		Expect(os.Symlink(filepath.Join(loras, "a.safetensors"), filepath.Join(models, "a.safetensors"))).To(Succeed())

		sd.loraRules = loraRulesFor(models, nil)
		refused(sd.checkPrompts("<lora:a:1>"))
		sd.loraRules = loraRulesFor(models, []string{"lora_dir:" + loras})
		Expect(sd.checkPrompts("<lora:a:1>")).To(Succeed())
		Expect(loraRulesFor("/m", []string{"lora_dir:l"}).LoraDir).To(Equal("/m/l"))
	})
})
