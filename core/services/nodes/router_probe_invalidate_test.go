package nodes

import (
	"context"
	"errors"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	ggrpc "google.golang.org/grpc"
)

// failingCallBackend answers its health check, and fails its inference calls
// with callErr.
type failingCallBackend struct {
	stubBackend
	callErr error
}

func (b *failingCallBackend) Predict(context.Context, *pb.PredictOptions, ...ggrpc.CallOption) (*pb.Reply, error) {
	return nil, b.callErr
}

func (b *failingCallBackend) PredictStream(context.Context, *pb.PredictOptions, func(*pb.Reply), ...ggrpc.CallOption) error {
	return b.callErr
}

var _ = Describe("The cached probe of a replica whose inference call failed", func() {
	const addr = "10.0.0.1:9001"

	var (
		node   *BackendNode
		att    *routeAttempt
		client func() grpc.Backend
		router *SmartRouter
	)

	BeforeEach(func() {
		node = &BackendNode{ID: "n1", Name: "node-1"}
		att = &routeAttempt{trackingKey: "m", modelName: "m"}
		router = NewSmartRouter(&fakeModelRouter{
			findAndLockNode: node,
			findAndLockNM:   &NodeModel{NodeID: "n1", ModelName: "m", Address: addr},
		}, SmartRouterOptions{ClientFactory: &recordingFactory{next: func() grpc.Backend { return client() }}})
	})

	// probed says that the replica still counts as seen well, so that the next
	// request is sent to it without a new probe.
	probed := func() bool { return router.probeCache.IsFresh(probeKey(node.ID, addr)) }

	route := func() grpc.Backend {
		GinkgoHelper()
		result := router.tryWarmPath(context.Background(), att)
		Expect(result).ToNot(BeNil())
		Expect(probed()).To(BeTrue(), "the route probed the replica")
		return result.Client
	}

	DescribeTable("is dropped only when the call did not reach the replica",
		func(callErr, dialErr error, want bool) {
			client = func() grpc.Backend {
				b := &failingCallBackend{callErr: callErr}
				b.healthResult, b.dialErr = true, dialErr
				return b
			}
			_, err := route().Predict(context.Background(), &pb.PredictOptions{})
			Expect(err).To(MatchError(callErr), "the caller gets the error unchanged")
			Expect(probed()).To(Equal(want), "after Predict")

			err = route().PredictStream(context.Background(), &pb.PredictOptions{}, func(*pb.Reply) {})
			Expect(err).To(MatchError(callErr))
			Expect(probed()).To(Equal(want), "after PredictStream")
		},
		Entry("no tunnel reaches the node",
			status.Error(codes.Unavailable, "dial failed"), errNoTunnel, false),
		Entry("the worker says that the backend is gone",
			status.Error(codes.Unavailable, "dial failed"), backendAnswer{errors.New("no such backend")}, false),
		Entry("the model answers with an error",
			status.Error(codes.InvalidArgument, "the prompt is too long"), nil, true),
		Entry("the model answers that its own upstream is unavailable",
			status.Error(codes.Unavailable, "upstream /v1/chat/completions stream failed: overloaded"), nil, true),
		Entry("the client gave up",
			status.Error(codes.Canceled, "context canceled"), nil, true),
		Entry("the client gave up while the dial was failing",
			status.Error(codes.Canceled, "context canceled"), errNoTunnel, true),
		Entry("the deadline of the request passed while the dial was running",
			status.Error(codes.DeadlineExceeded, "context deadline exceeded"), grpc.ErrDialPending, true),
	)

	It("is dropped when a direct connection is refused", func() {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		gone := l.Addr().String()
		Expect(l.Close()).To(Succeed())

		router.probeCache.markFresh(probeKey(node.ID, addr))
		tracked := router.trackedClient(grpc.NewClient(gone, true, nil, false), node, addr, "m", 0)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err = tracked.Predict(ctx, &pb.PredictOptions{})
		Expect(status.Code(err)).To(Equal(codes.Unavailable))
		Expect(probed()).To(BeFalse())
	})

	It("is kept when the caller cancels a call to a direct address", func() {
		router.probeCache.markFresh(probeKey(node.ID, addr))
		tracked := router.trackedClient(grpc.NewClient("127.0.0.1:1", true, nil, false), node, addr, "m", 0)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := tracked.Predict(ctx, &pb.PredictOptions{})
		Expect(err).To(HaveOccurred())
		Expect(probed()).To(BeTrue())
	})
})
