package nodes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/mudler/LocalAI/core/privacy"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The client of a replica on a worker", func() {
	It("asks the worker to hide the output for calls that the tracking of requests does not cover", func() {
		var asked sync.Map
		worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Store(r.URL.Path, true)
			w.WriteHeader(http.StatusNoContent)
		}))
		DeferCleanup(worker.Close)
		node := &BackendNode{ID: "n1", HTTPAddress: worker.Listener.Addr().String()}
		router := &SmartRouter{registry: &fakeModelRouter{}, outputHider: NewOutputHider(DirectWorkerNetDialer(), ""), probeCache: newProbeCache(0)}

		for name, call := range map[string]func(ctx context.Context, b grpc.Backend){
			"tokenize":   func(ctx context.Context, b grpc.Backend) { _, _ = b.TokenizeString(ctx, &pb.PredictOptions{}) },
			"stores":     func(ctx context.Context, b grpc.Backend) { _, _ = b.StoresFind(ctx, &pb.StoresFindOptions{}) },
			"vad":        func(ctx context.Context, b grpc.Backend) { _, _ = b.VAD(ctx, &pb.VADRequest{}) },
			"transcript": func(ctx context.Context, b grpc.Backend) { _, _ = b.AudioTranscriptionLive(ctx) },
			"transform":  func(ctx context.Context, b grpc.Backend) { _, _ = b.AudioTransformStream(ctx) },
		} {
			path := fmt.Sprintf("/v1/backend-logs/%s#0/hide", name)
			// Nothing listens there: the worker is asked before the call is sent.
			client := router.trackedClient(grpc.NewClient("127.0.0.1:1", true, nil, false), node, "127.0.0.1:1", name, 0)
			call(context.Background(), client)
			_, told := asked.Load(path)
			Expect(told).To(BeFalse(), name)
			call(privacy.WithLevel(context.Background(), privacy.ZeroRetention), client)
			_, told = asked.Load(path)
			Expect(told).To(BeTrue(), name)
		}
	})
})
