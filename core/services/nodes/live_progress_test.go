// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
	"net"
	"time"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

type liveTracker struct {
	recordingTracker
	hub *hosttelemetry.Hub
}

func (t *liveTracker) Telemetry() *hosttelemetry.Hub { return t.hub }

type progressBackend struct{ pb.UnimplementedBackendServer }

func (*progressBackend) PredictStream(in *pb.PredictOptions, stream pb.Backend_PredictStreamServer) error {
	if in.GetReportTokenProgress() {
		for _, count := range []int32{1, 1, 5, 3, 8} {
			if err := stream.Send(&pb.Reply{ProgressTokens: count, ProgressOnly: true}); err != nil {
				return err
			}
		}
	}
	if err := stream.Send(&pb.Reply{Message: []byte("hello")}); err != nil {
		return err
	}
	return stream.Send(&pb.Reply{Tokens: 10, TimingTokenGeneration: 1000})
}

var _ = Describe("Live worker progress", func() {
	const node, model = "worker", "llama"
	var (
		now     time.Time
		tracker *liveTracker
	)
	BeforeEach(func() {
		now = time.Unix(1000, 0)
		tracker = &liveTracker{hub: hosttelemetry.NewWithClock(func() time.Time { return now })}
	})

	It("receives progress through gRPC and file staging without forwarding extra callbacks", func() {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server := ggrpc.NewServer()
		pb.RegisterBackendServer(server, &progressBackend{})
		go func() { _ = server.Serve(lis) }()
		DeferCleanup(server.Stop)
		router := &SmartRouter{clientFactory: NewTokenClientFactory(""), fileStager: &fakeFileStager{}}
		inner := router.buildClientForAddr(&BackendNode{ID: node}, lis.Addr().String(), false)
		client := NewInFlightTrackingClient(inner, tracker, node, model, 0)

		var delivered []*pb.Reply
		err = client.PredictStream(context.Background(), &pb.PredictOptions{ReportTokenProgress: true}, func(reply *pb.Reply) {
			delivered = append(delivered, reply)
			if len(reply.Message) > 0 {
				now = now.Add(10 * time.Second)
				p := tracker.hub.Live(node, model)
				Expect(p.Generating).To(HaveValue(Equal(1)))
				Expect(p.OutputTPS).To(HaveValue(Equal(0.8)))
				Expect(tracker.samples).To(BeEmpty())
			}
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(delivered).To(HaveLen(2))
		Expect(string(delivered[0].Message)).To(Equal("hello"))
		Expect(delivered[1].Tokens).To(Equal(int32(10)))
		Expect(tracker.samples).To(HaveLen(1))
		Expect(tracker.samples[0].CompletionTokens).To(Equal(10))
		Expect(tracker.hub.Live(node, "").Generating).To(HaveValue(BeZero()))
		now = now.Add(time.Second)
		Expect(tracker.hub.Live(node, "").OutputTPS).To(HaveValue(Equal(0.2)))
	})

	It("filters metadata even without an inference recorder", func() {
		inner := &fakeGRPCBackend{streamReplies: []*pb.Reply{{ProgressTokens: 1, ProgressOnly: true}, {Tokens: 1}}}
		client := NewInFlightTrackingClient(inner, &fakeInFlightTracker{}, node, model, 0)
		calls := 0
		err := client.PredictStream(context.Background(), &pb.PredictOptions{}, func(*pb.Reply) { calls++ })
		Expect(err).NotTo(HaveOccurred())
		Expect(calls).To(Equal(1))
	})

	It("releases unary and streamed requests after failure or cancellation", func() {
		inner := &fakeGRPCBackend{
			predictErr: context.DeadlineExceeded, streamErr: context.Canceled,
			streamReplies: []*pb.Reply{{ProgressTokens: 2, ProgressOnly: true}},
		}
		client := NewInFlightTrackingClient(inner, tracker, node, model, 0)
		unary := NewInFlightTrackingClient(inner, tracker, node, "other", 0)
		_, err := unary.Predict(context.Background(), &pb.PredictOptions{})
		Expect(err).To(MatchError(context.DeadlineExceeded))
		err = client.PredictStream(context.Background(), &pb.PredictOptions{}, func(*pb.Reply) { Fail("unexpected output") })
		Expect(err).To(MatchError(context.Canceled))
		now = now.Add(10 * time.Second)
		p := tracker.hub.Live(node, model)
		Expect(tracker.hub.Live(node, "other").InFlight).To(HaveValue(BeZero()))
		Expect(p.InFlight).To(HaveValue(BeZero()))
		Expect(p.Generating).To(HaveValue(BeZero()))
		Expect(p.OutputTPS).To(HaveValue(Equal(0.2)))
		Expect(tracker.samples).To(BeEmpty())
	})
})
