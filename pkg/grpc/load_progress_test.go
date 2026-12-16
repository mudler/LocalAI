package grpc

import (
	"context"
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	gogrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// progressBackend answers LoadProgress; plainBackend is a backend built before
// the RPC existed.
type progressBackend struct {
	pb.UnimplementedBackendServer
	resp *pb.LoadProgressResponse
}

func (b *progressBackend) LoadProgress(context.Context, *pb.HealthMessage) (*pb.LoadProgressResponse, error) {
	return b.resp, nil
}

type plainBackend struct {
	pb.UnimplementedBackendServer
}

func serveBackend(srv pb.BackendServer) string {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())
	s := gogrpc.NewServer()
	pb.RegisterBackendServer(s, srv)
	go func() { _ = s.Serve(lis) }()
	DeferCleanup(s.Stop)
	return lis.Addr().String()
}

type loadProgressClient interface {
	LoadProgress(ctx context.Context) (*pb.LoadProgressResponse, error)
}

var _ = Describe("LoadProgress RPC", func() {
	It("returns the progress a backend reports", func() {
		addr := serveBackend(&progressBackend{resp: &pb.LoadProgressResponse{Reported: true, Progress: 0.42, Stage: "text_model"}})
		c, ok := NewClientWithToken(addr, false, nil, false, "").(loadProgressClient)
		Expect(ok).To(BeTrue(), "the gRPC client exposes LoadProgress")

		resp, err := c.LoadProgress(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.GetReported()).To(BeTrue())
		Expect(resp.GetProgress()).To(BeNumerically("~", 0.42, 1e-6))
		Expect(resp.GetStage()).To(Equal("text_model"))
	})

	It("answers Unimplemented for a backend without the RPC", func() {
		addr := serveBackend(&plainBackend{})
		c := NewClientWithToken(addr, false, nil, false, "").(loadProgressClient)
		_, err := c.LoadProgress(context.Background())
		Expect(status.Code(err)).To(Equal(codes.Unimplemented))
	})

	It("answers Unimplemented from the generic Go backend server", func() {
		// Go backends serve through pkg/grpc's server, which embeds the
		// unimplemented base: they keep working and report no progress.
		var s pb.BackendServer = &server{}
		_, err := s.LoadProgress(context.Background(), &pb.HealthMessage{})
		Expect(status.Code(err)).To(Equal(codes.Unimplemented))
	})

	It("is not blocked by a LoadModel holding the client's operation lock", func() {
		addr := serveBackend(&progressBackend{resp: &pb.LoadProgressResponse{Reported: true, Progress: 0.1}})
		c := NewClientWithToken(addr, false, nil, false, "").(*Client)
		c.opMutex.Lock()
		defer c.opMutex.Unlock()
		resp, err := c.LoadProgress(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.GetReported()).To(BeTrue())
	})
})
