package grpc

import (
	"context"
	"sync/atomic"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gogrpc "google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

type wrappedBackend struct{ Backend }

func (w wrappedBackend) Unwrap() Backend { return w.Backend }

var _ = Describe("The guard of the calls that carry content", func() {
	// A method may be here only when neither the request nor the backend's work
	// on it can hold anything of a user. When this spec fails for a new method,
	// it is guarded already: do not add it only to make the spec pass.
	noContent := map[string]string{
		"Health":        "asks whether the process answers",
		"Free":          "unloads the model",
		"LoadModel":     "carries the configuration of the model",
		"LoadProgress":  "reports how far the load is",
		"Status":        "reports the memory and the state",
		"GetMetrics":    "reports counters",
		"ModelMetadata": "reads the metadata of the model file",
	}

	It("runs for every method of the backend service, except those without content", func() {
		lis, _ := serveCounting("127.0.0.1:0")
		client := NewClient(lis.Addr().String(), true, nil, false)
		DeferCleanup(func() { CloseBackend(client) })
		var begun, ended atomic.Int32
		Expect(GuardCalls(wrappedBackend{wrappedBackend{client}}, func(context.Context) func() {
			begun.Add(1)
			return func() { ended.Add(1) }
		})).To(BeTrue())
		conn, err := client.(*Client).dial()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conn.Close)

		calls := map[string]func(ctx context.Context, method string){}
		for _, m := range pb.Backend_ServiceDesc.Methods {
			calls[m.MethodName] = func(ctx context.Context, method string) {
				_ = conn.Invoke(ctx, method, &emptypb.Empty{}, &emptypb.Empty{})
			}
		}
		for _, s := range pb.Backend_ServiceDesc.Streams {
			calls[s.StreamName] = func(ctx context.Context, method string) {
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				_, _ = conn.NewStream(ctx, &gogrpc.StreamDesc{ServerStreams: true, ClientStreams: true}, method)
			}
		}
		Expect(len(calls)).To(BeNumerically(">", len(noContent)))
		for name := range noContent {
			Expect(calls).To(HaveKey(name))
		}
		for name, call := range calls {
			begun.Store(0)
			ended.Store(0)
			call(context.Background(), "/"+pb.Backend_ServiceDesc.ServiceName+"/"+name)
			want := int32(1)
			if noContent[name] != "" {
				want = 0
			}
			Expect(begun.Load()).To(Equal(want), name)
			Eventually(ended.Load).Should(Equal(want), name)
		}
	})

	It("holds a stream until the stream ends", func() {
		lis, stop := serveCounting("127.0.0.1:0")
		client := NewClient(lis.Addr().String(), true, nil, false)
		DeferCleanup(func() { CloseBackend(client) })
		var open atomic.Int32
		GuardCalls(client, func(context.Context) func() {
			open.Add(1)
			return func() { open.Add(-1) }
		})
		conn, err := client.(*Client).dial()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conn.Close)
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := conn.NewStream(ctx, &gogrpc.StreamDesc{ServerStreams: true, ClientStreams: true}, pb.Backend_AudioTranscriptionLive_FullMethodName)
		Expect(err).NotTo(HaveOccurred())
		Consistently(open.Load, "200ms").Should(Equal(int32(1)))
		cancel()
		_ = stream.RecvMsg(&emptypb.Empty{})
		Eventually(open.Load).Should(BeZero())

		// A stream that cannot open must not hold the guard.
		stop()
		_, _ = client.AudioTranscriptionLive(context.Background())
		Eventually(open.Load, "5s").Should(BeZero())
	})

	It("says when there is no connection to guard", func() {
		Expect(GuardCalls(wrappedBackend{nil}, func(context.Context) func() { return func() {} })).To(BeFalse())
	})
})
