package nodes

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	ggrpc "google.golang.org/grpc"
)

// outputReleaseStager records the order of the fetches and releases of the
// output files a call allocates on the worker.
type outputReleaseStager struct {
	fakeFileStager
	events []string
}

func (s *outputReleaseStager) AllocRemoteTemp(context.Context, string) (string, error) {
	return "/staging/localai-output-1.tmp", nil
}

func (s *outputReleaseStager) FetchRemote(_ context.Context, _, remotePath, _ string) error {
	s.events = append(s.events, "fetch "+remotePath)
	return nil
}

func (s *outputReleaseStager) ReleaseRemoteTemp(_ context.Context, _, remotePath string) error {
	s.events = append(s.events, "release "+remotePath)
	return nil
}

type outputTTSBackend struct {
	grpc.Backend
	result *pb.Result
	err    error
}

func (b *outputTTSBackend) TTS(context.Context, *pb.TTSRequest, ...ggrpc.CallOption) (*pb.Result, error) {
	return b.result, b.err
}

type outputTransformBackend struct {
	grpc.Backend
}

func (b *outputTransformBackend) AudioTransform(_ context.Context, in *pb.AudioTransformRequest, _ ...ggrpc.CallOption) (*pb.AudioTransformResult, error) {
	stem := strings.TrimSuffix(in.Dst, ".tmp") + ".vocals.tmp"
	return &pb.AudioTransformResult{Dst: in.Dst, Stems: []*pb.AudioTransformStem{{Name: "vocals", Dst: stem}}}, nil
}

var _ = Describe("Output files allocated on the worker", func() {
	It("releases the TTS output after it was fetched", func(ctx SpecContext) {
		stager := &outputReleaseStager{}
		client := NewFileStagingClient(&outputTTSBackend{result: &pb.Result{Success: true}}, stager, "worker-1")

		_, err := client.TTS(ctx, &pb.TTSRequest{Dst: "/generated/audio/tts.wav"})
		Expect(err).NotTo(HaveOccurred())
		Expect(stager.events).To(Equal([]string{
			"fetch /staging/localai-output-1.tmp",
			"release /staging/localai-output-1.tmp",
		}))
	})

	It("releases the TTS output when the call fails", func(ctx SpecContext) {
		stager := &outputReleaseStager{}
		client := NewFileStagingClient(&outputTTSBackend{err: errors.New("backend gone")}, stager, "worker-1")

		_, err := client.TTS(ctx, &pb.TTSRequest{Dst: "/generated/audio/tts.wav"})
		Expect(err).To(HaveOccurred())
		Expect(stager.events).To(Equal([]string{"release /staging/localai-output-1.tmp"}))
	})

	It("does not fetch the output of a failed synthesis", func(ctx SpecContext) {
		stager := &outputReleaseStager{}
		client := NewFileStagingClient(&outputTTSBackend{result: &pb.Result{Success: false}}, stager, "worker-1")

		_, err := client.TTS(ctx, &pb.TTSRequest{Dst: "/generated/audio/tts.wav"})
		Expect(err).NotTo(HaveOccurred())
		Expect(stager.events).To(Equal([]string{"release /staging/localai-output-1.tmp"}))
	})

	It("releases the transform output and its stems", func(ctx SpecContext) {
		stager := &outputReleaseStager{}
		client := NewFileStagingClient(&outputTransformBackend{}, stager, "worker-1")

		_, err := client.AudioTransform(ctx, &pb.AudioTransformRequest{Dst: "/generated/audio/out.wav"})
		Expect(err).NotTo(HaveOccurred())
		Expect(stager.events).To(ContainElements(
			"release /staging/localai-output-1.tmp",
			"release /staging/localai-output-1.vocals.tmp",
		))
	})

	It("accepts only the base names of allocated output files", func() {
		Expect(IsOutputTempName("localai-output-123.tmp")).To(BeTrue())
		Expect(IsOutputTempName("localai-staging-123.tmp")).To(BeTrue())
		Expect(IsOutputTempName("localai-output-123.vocals.tmp")).To(BeTrue())
		for _, name := range []string{"", "model.gguf", "localai-output-1.wav", "../localai-output-1.tmp",
			"ephemeral/a/b/localai-output-1.tmp", `x\localai-output-1.tmp`, "localai-output-..tmp"} {
			Expect(IsOutputTempName(name)).To(BeFalse(), name)
		}
	})

	It("removes a released output file through the worker's file server", func() {
		stagingDir := GinkgoT().TempDir()
		output := filepath.Join(stagingDir, "localai-output-42.tmp")
		staged := filepath.Join(stagingDir, "model.gguf")
		Expect(os.WriteFile(output, []byte("wav"), 0o600)).To(Succeed())
		Expect(os.WriteFile(staged, []byte("weights"), 0o600)).To(Succeed())
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server, err := StartFileTransferServerWithListener(lis, stagingDir, GinkgoT().TempDir(), GinkgoT().TempDir(), "", 0)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = server.Shutdown(context.Background()) })

		stager := NewHTTPFileStager(func(string) (string, error) { return lis.Addr().String(), nil }, "", DirectWorkerNetDialer())
		Expect(stager.ReleaseRemoteTemp(context.Background(), "worker-1", output)).To(Succeed())
		Expect(output).NotTo(BeAnExistingFile())
		Expect(staged).To(BeAnExistingFile())

		// Released twice, or swept before the release: still released.
		Expect(stager.ReleaseRemoteTemp(context.Background(), "worker-1", output)).To(Succeed())
		Expect(stager.ReleaseRemoteTemp(context.Background(), "worker-1", staged)).NotTo(Succeed())
		Expect(staged).To(BeAnExistingFile())
	})
})
