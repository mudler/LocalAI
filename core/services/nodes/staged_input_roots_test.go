// SPDX-License-Identifier: MIT
package nodes

import (
	"os"
	"path/filepath"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("FileStagingClient input directories", func() {
	var (
		stager        *fakeFileStager
		video         *capturingVideoBackend
		tts           *capturingTTSBackend
		root, outside string
	)

	BeforeEach(func() {
		base := GinkgoT().TempDir()
		root, outside = filepath.Join(base, "generated"), filepath.Join(base, "other")
		for _, dir := range []string{root, outside, filepath.Join(base, "tmp")} {
			Expect(os.Mkdir(dir, 0o750)).To(Succeed())
		}
		// The temporary directory is always allowed, so move it aside.
		GinkgoT().Setenv("TMPDIR", filepath.Join(base, "tmp"))
		GinkgoT().Setenv("TMP", filepath.Join(base, "tmp"))
		Expect(os.WriteFile(filepath.Join(root, "in.png"), []byte("in"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(outside, "out.png"), []byte("out"), 0o600)).To(Succeed())
		stager, video, tts = &fakeFileStager{}, &capturingVideoBackend{}, &capturingTTSBackend{}
	})

	stage := func(ctx SpecContext, path string) error {
		_, err := NewFileStagingClient(video, stager, "w", root).GenerateVideo(ctx, &pb.GenerateVideoRequest{StartImage: path})
		return err
	}
	expectRefused := func(err error) {
		GinkgoHelper()
		Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "%v", err)
		Expect(stager.ensureCalls).To(BeEmpty())
	}

	It("sends a file below an input directory", func(ctx SpecContext) {
		Expect(stage(ctx, filepath.Join(root, "in.png"))).To(Succeed())
		Expect(stager.ensureCalls).To(HaveLen(1))
	})

	It("sends a file of the temporary directory", func(ctx SpecContext) {
		path := filepath.Join(os.TempDir(), "clip.wav")
		Expect(os.WriteFile(path, []byte("x"), 0o600)).To(Succeed())
		Expect(stage(ctx, path)).To(Succeed())
		Expect(stager.ensureCalls).To(HaveLen(1))
	})

	It("refuses a file elsewhere, also when it does not exist", func(ctx SpecContext) {
		expectRefused(stage(ctx, filepath.Join(outside, "out.png")))
		expectRefused(stage(ctx, filepath.Join(outside, "missing", "out.png")))
		expectRefused(stage(ctx, root+"/../other/out.png"))
	})

	It("does not mistake a directory with the same prefix for an input directory", func(ctx SpecContext) {
		expectRefused(stage(ctx, root+"-2/in.png"))
	})

	It("follows links before it decides", func(ctx SpecContext) {
		Expect(os.Symlink(outside, filepath.Join(root, "dir"))).To(Succeed())
		Expect(os.Symlink(filepath.Join(outside, "out.png"), filepath.Join(root, "file.png"))).To(Succeed())
		expectRefused(stage(ctx, filepath.Join(root, "file.png")))
		expectRefused(stage(ctx, filepath.Join(root, "dir", "out.png")))

		// An input directory that is itself a link is fine.
		link := filepath.Join(outside, "generated-link")
		Expect(os.Symlink(root, link)).To(Succeed())
		_, err := NewFileStagingClient(video, stager, "w", link).GenerateVideo(ctx,
			&pb.GenerateVideoRequest{StartImage: filepath.Join(link, "in.png")})
		Expect(err).NotTo(HaveOccurred())
		Expect(stager.ensureCalls).To(HaveLen(1))
	})

	It("refuses reference frames and reference clips elsewhere", func(ctx SpecContext) {
		_, err := NewFileStagingClient(video, stager, "w", root).GenerateVideo(ctx,
			&pb.GenerateVideoRequest{RefVideos: []*pb.VideoReference{{FramesDir: outside}}})
		expectRefused(err)
		_, err = NewFileStagingClient(tts, stager, "w", root).TTS(ctx, &pb.TTSRequest{Params: map[string]string{
			"multi_reference_cond": `[{"audio":"` + filepath.Join(outside, "out.png") + `","text":"t"}]`}})
		expectRefused(err)
	})

	It("sends the voice an operator chose from any directory", func(ctx SpecContext) {
		path := filepath.Join(outside, "out.png")
		client := NewFileStagingClient(tts, stager, "w", root)
		_, err := client.TTS(ctx, &pb.TTSRequest{Voice: path})
		Expect(err).NotTo(HaveOccurred())
		Expect(client.TTSStream(ctx, &pb.TTSRequest{Voice: path}, nil)).To(Succeed())
		Expect(stager.ensureCalls).To(HaveLen(2))
	})

	It("sends a file marked as chosen by the operator, and only that one", func(ctx SpecContext) {
		workerFiles := &diarizationStager{root: GinkgoT().TempDir()}
		client := NewFileStagingClient(&voiceStagingBackend{workerRoot: workerFiles.root}, workerFiles, "w", root)
		path := filepath.Join(outside, "out.png")
		marked := WithOperatorInput(ctx, path)
		_, err := client.VoiceEmbed(marked, &pb.VoiceEmbedRequest{Audio: filepath.Join(outside, "other.wav")})
		expectRefused(err)
		_, err = client.VoiceEmbed(marked, &pb.VoiceEmbedRequest{Audio: path})
		Expect(err).NotTo(HaveOccurred())
		Expect(workerFiles.ensureCalls).To(HaveLen(1))
	})
})
