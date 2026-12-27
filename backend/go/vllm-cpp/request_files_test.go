package main

import (
	"os"
	"path/filepath"
	"unsafe"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("Files named by a video request", func() {
	var (
		v                          *VllmCpp
		called                     bool
		image, frame, audio        string
		models, loras, clip, still string
	)

	BeforeEach(func() {
		gen, last := vllmVideoGenerate, vllmLastError
		DeferCleanup(func() { vllmVideoGenerate, vllmLastError = gen, last })
		called, image, frame, audio = false, "", "", ""
		vllmVideoGenerate = func(_ uintptr, params, _ unsafe.Pointer) int32 {
			called = true
			vp := (*cVideoParams)(params)
			image, audio = goString(vp.RefImage), goString(vp.RefAudio)
			if dir := goString(vp.RefVideo); dir != "" {
				content, err := os.ReadFile(filepath.Join(dir, "frame_000001.ppm"))
				Expect(err).NotTo(HaveOccurred())
				frame = string(content)
			}
			return vllmOK + 1 // stop here: nothing to mux
		}
		vllmLastError = func() string { return "stub" }

		models, loras, clip = GinkgoT().TempDir(), GinkgoT().TempDir(), GinkgoT().TempDir()
		still = filepath.Join(clip, "0000.png")
		Expect(os.WriteFile(still, []byte("P6\n2 2\n255\nfirst"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(clip, "0001.png"), []byte("P6\n2 2\n255\nsecond"), 0o600)).To(Succeed())
		v = &VllmCpp{videoEngine: 1, modelsDir: models}
		v.opts.video.partition = partitionRef2VA
		v.opts.video.loraDir = loras
	})

	generate := func(req *pb.GenerateVideoRequest) error {
		req.Dst = filepath.Join(GinkgoT().TempDir(), "o.mp4")
		if req.Prompt == "" {
			req.Prompt = "x"
		}
		return v.GenerateVideo(req)
	}
	refused := func(err error) {
		GinkgoHelper()
		Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "%v", err)
		Expect(called).To(BeFalse())
	}

	It("points params.ref_image and params.ref_video to the reference fields", func() {
		for _, key := range []string{"ref_image", "ref_video"} {
			err := generate(&pb.GenerateVideoRequest{Params: map[string]string{key: "a"}})
			refused(err)
			Expect(err).To(MatchError(ContainSubstring("use " + key + "s")))
		}
	})

	It("reads the staged reference image and audio", func() {
		Expect(generate(&pb.GenerateVideoRequest{RefImages: []string{still}, RefAudios: []string{"/a.wav"}})).To(MatchError(ContainSubstring("stub")))
		Expect(image).To(Equal(still))
		Expect(audio).To(Equal("/a.wav"))
	})

	It("reads the staged reference frames under the names of the engine", func() {
		Expect(generate(&pb.GenerateVideoRequest{RefVideos: []*pb.VideoReference{{FramesDir: clip}}})).To(MatchError(ContainSubstring("stub")))
		Expect(frame).To(HaveSuffix("second"))
	})

	It("refuses more references than the engine takes", func() {
		refused(generate(&pb.GenerateVideoRequest{RefImages: []string{still, still}}))
		refused(generate(&pb.GenerateVideoRequest{Audio: "/a.wav", RefAudios: []string{"/b.wav"}}))
		refused(generate(&pb.GenerateVideoRequest{RefVideos: []*pb.VideoReference{{FramesDir: clip, Audio: "/a.wav"}}}))
	})

	It("lets a prompt name only a LoRA of the LoRA directory", func() {
		outside := filepath.Join(GinkgoT().TempDir(), "o.safetensors")
		Expect(os.WriteFile(outside, nil, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(loras, "in.safetensors"), nil, 0o600)).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(loras, "link.safetensors"))).To(Succeed())
		for _, name := range []string{outside, "../o", "link", "LINK"} {
			refused(generate(&pb.GenerateVideoRequest{Prompt: "x <lora:" + name + ":1>"}))
		}
		Expect(generate(&pb.GenerateVideoRequest{Prompt: "x <lora:in:1>"})).To(MatchError(ContainSubstring("stub")))
	})
})
