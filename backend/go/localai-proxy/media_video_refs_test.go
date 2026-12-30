package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("GenerateVideo references", func() {
	var up *fakeUpstream

	BeforeEach(func() {
		up = newFakeUpstream()
		DeferCleanup(up.Close)
	})

	It("sends ref_images, ref_videos and ref_audios inline", func() {
		p := loadProxy(up, nil)
		up.replyJSON("/video", map[string]any{
			"data": []map[string]any{{"b64_json": b64("mp4-bytes")}},
		})
		refImage := writeInput("ref.png", "ref-image")
		refAudio := writeInput("ref.wav", "ref-audio")
		clipAudio := writeInput("clip.wav", "clip-audio")
		frames := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(frames, "frame_0001.png"), []byte("f1"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(frames, "frame_0000.png"), []byte("f0"), 0o600)).To(Succeed())
		dst := filepath.Join(GinkgoT().TempDir(), "out.mp4")

		Expect(p.GenerateVideo(&pb.GenerateVideoRequest{
			Prompt: "a dog", Dst: dst,
			RefImages: []string{refImage},
			RefVideos: []*pb.VideoReference{{FramesDir: frames, Fps: 12, Audio: clipAudio}},
			RefAudios: []string{refAudio},
		})).To(Succeed())

		req := up.last()
		Expect(req.JSON).To(HaveKeyWithValue("ref_images", []any{b64("ref-image")}))
		Expect(req.JSON).To(HaveKeyWithValue("ref_audios", []any{b64("ref-audio")}))
		Expect(req.JSON).To(HaveKeyWithValue("ref_videos", []any{map[string]any{
			"frames": []any{b64("f0"), b64("f1")}, "fps": float64(12), "audio": b64("clip-audio"),
		}}))
	})

	It("leaves the reference fields out when there are none", func() {
		p := loadProxy(up, nil)
		up.replyJSON("/video", map[string]any{
			"data": []map[string]any{{"b64_json": b64("mp4-bytes")}},
		})
		Expect(p.GenerateVideo(&pb.GenerateVideoRequest{Prompt: "a dog", Dst: filepath.Join(GinkgoT().TempDir(), "out.mp4")})).To(Succeed())
		req := up.last()
		Expect(req.JSON).NotTo(HaveKey("ref_images"))
		Expect(req.JSON).NotTo(HaveKey("ref_videos"))
		Expect(req.JSON).NotTo(HaveKey("ref_audios"))
	})
})
