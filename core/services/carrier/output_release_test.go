package carrier_test

import (
	"context"
	"net"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/nodes"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

// writingTTSBackend plays a worker backend: it writes the output file into the
// staging directory at the path that the client allocated.
type writingTTSBackend struct {
	grpc.Backend
	stagingDir string
}

func (b *writingTTSBackend) TTS(_ context.Context, in *pb.TTSRequest, _ ...ggrpc.CallOption) (*pb.Result, error) {
	err := os.WriteFile(filepath.Join(b.stagingDir, filepath.Base(in.Dst)), []byte("wav"), 0o600)
	return &pb.Result{Success: err == nil}, err
}

var _ = Describe("Output files of a request on the frontend stager", func() {
	It("removes the output file from the worker after the response", func(ctx SpecContext) {
		stagingDir := GinkgoT().TempDir()
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server, err := nodes.StartFileTransferServerWithListener(lis, stagingDir, GinkgoT().TempDir(), GinkgoT().TempDir(), "", 0)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = server.Shutdown(context.Background()) })

		// The route carries the real HTTP stager; the frontend reaches it only
		// through the holder that the application wires in.
		route := newFakeCarrier(nodes.RouteDirect)
		route.set.Files = nodes.NewHTTPFileStager(func(string) (string, error) { return lis.Addr().String(), nil }, "", nodes.DirectWorkerNetDialer())
		stager := carrier.NewFiles(tableFrom(nil, route))

		client := nodes.NewFileStagingClient(&writingTTSBackend{stagingDir: stagingDir}, stager, "worker-1")
		dst := filepath.Join(GinkgoT().TempDir(), "tts.wav")
		_, err = client.TTS(ctx, &pb.TTSRequest{Dst: dst})
		Expect(err).NotTo(HaveOccurred())

		Expect(dst).To(BeAnExistingFile(), "the frontend fetched the output")
		left, err := filepath.Glob(filepath.Join(stagingDir, "localai-output-*.tmp"))
		Expect(err).NotTo(HaveOccurred())
		Expect(left).To(BeEmpty(), "the output file stayed on the worker")
	})
})
