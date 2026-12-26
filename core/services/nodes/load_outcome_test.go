package nodes

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("Load outcome hook", func() {
	var (
		reg      *fakeModelRouter
		backend  *stubBackend
		unloader *fakeUnloader
		router   *SmartRouter
		mu       sync.Mutex
		got      []LoadOutcomeEvent
	)

	BeforeEach(func() {
		got = nil
		reg = &fakeModelRouter{findAndLockErr: errors.New("not found")}
		reg.findIdleNode = &BackendNode{ID: "n1", Name: "worker-a", Address: "10.0.0.1:50051"}
		backend = &stubBackend{healthResult: true, loadResult: &pb.Result{Success: true}}
		unloader = &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "10.0.0.1:9001"}}
		router = NewSmartRouter(reg, SmartRouterOptions{Unloader: unloader, ClientFactory: &stubClientFactory{client: backend}})
		router.SetLoadOutcomeHook(func(ev LoadOutcomeEvent) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, ev)
		})
	})

	route := func(ctx context.Context) error {
		_, err := router.Route(ctx, "qwen", "models/qwen.gguf", "llama-cpp", "", &pb.ModelOptions{Model: "models/qwen.gguf"}, false)
		return err
	}
	events := func() []LoadOutcomeEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]LoadOutcomeEvent(nil), got...)
	}

	It("reports a load that succeeded, with its worker", func() {
		Expect(route(context.Background())).To(Succeed())
		Expect(events()).To(HaveLen(1))
		ev := events()[0]
		Expect(ev.Err).ToNot(HaveOccurred())
		Expect(ev.Model).To(Equal("qwen"))
		Expect(ev.NodeID).To(Equal("n1"))
		Expect(ev.NodeName).To(Equal("worker-a"))
		Expect(ev.Backend).To(Equal("llama-cpp"))
		Expect(ev.StartedAt).To(BeTemporally("~", time.Now(), time.Minute))
	})

	It("reports what the backend said when it refused the model", func() {
		backend.loadResult = nil
		backend.loadErr = status.Error(codes.Internal, "Failed to load model: models/qwen.gguf")
		Expect(route(context.Background())).ToNot(Succeed())
		Expect(events()).ToNot(BeEmpty())
		Expect(events()[0].NodeID).To(Equal("n1"))
		Expect(events()[0].Err).To(MatchError(ContainSubstring("Failed to load model")))
	})

	It("reports a backend that could not be installed on the worker", func() {
		unloader.installReply = &workerctl.BackendInstallReply{Success: false, Error: "no space left on device"}
		Expect(route(context.Background())).ToNot(Succeed())
		Expect(events()).ToNot(BeEmpty())
		Expect(events()[0].Err).To(MatchError(ContainSubstring("no space left on device")))
	})

	It("says nothing when no worker was chosen", func() {
		reg.findIdleNode = nil
		reg.findIdleErr = errors.New("none")
		reg.findLeastLoadedErr = errors.New("none")
		Expect(route(context.Background())).ToNot(Succeed())
		Expect(events()).To(BeEmpty())
	})

	DescribeTable("tells a load that failed from one that nobody wants any more",
		func(cause, err error, givenUp bool) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			if cause != nil {
				cancel(cause)
			}
			Expect(loadGivenUp(ctx, err)).To(Equal(givenUp))
		},
		Entry("backend error", nil, status.Error(codes.Internal, "bad file"), false),
		Entry("the load call ran out of time", nil, context.DeadlineExceeded, false),
		Entry("a phase ran out of time", &LoadPhaseTimeoutError{Phase: "loading"}, context.Canceled, false),
		Entry("the worker lost the load", ErrLoadOperationLost, context.Canceled, false),
		Entry("cancelled by an administrator", context.Canceled, status.Error(codes.Canceled, "context canceled"), true),
		Entry("the backend saw a cancel", nil, status.Error(codes.Canceled, "cancelled"), true),
		Entry("lease lost to another frontend", ErrLoadLeaseExpired, context.Canceled, true),
		Entry("configuration changed", nil, ErrStaleModelConfigRevision, true),
	)
})
