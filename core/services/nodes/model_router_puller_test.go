package nodes

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var (
	_ PromptCachePuller         = (*promptcachesvc.Puller)(nil)
	_ promptcachesvc.PullSender = (PromptCacheControl)(nil)
)

type recordingPuller struct {
	calls  [][2]string
	during func()
}

func (p *recordingPuller) BeforeInference(_ context.Context, nodeID, model16 string) {
	p.calls = append(p.calls, [2]string{nodeID, model16})
	if p.during != nil {
		p.during()
	}
}

type staticCandidates struct {
	entries []workerctl.PromptCacheEntryRef
	models  []string
}

func (c *staticCandidates) Candidates(_ context.Context, model16, _ string, _ int) ([]workerctl.PromptCacheEntryRef, error) {
	c.models = append(c.models, model16)
	return c.entries, nil
}

func (c *staticCandidates) Routed(context.Context, string, string, string) error { return nil }

func (c *staticCandidates) Grant(_ context.Context, _ string, refs []workerctl.PromptCacheEntryRef) ([]workerctl.PromptCacheEntryRef, error) {
	return refs, nil
}

var _ = Describe("ModelRouterAdapter with a prompt cache puller", func() {
	var (
		registry *fakeModelRouterForSmartRouter
		factory  *fakeBackendClientFactory
		adapter  *ModelRouterAdapter
	)

	route := func(ctx context.Context) (string, error) {
		m, err := adapter.Route(ctx, "llama-cpp", "my-model", "dir/weights.gguf", "/models/dir/weights.gguf", "", &pb.ModelOptions{}, false)
		if err != nil {
			return "", err
		}
		return m.ID, nil
	}

	BeforeEach(func() {
		registry = newFakeModelRouterForSmartRouter()
		registry.node = &BackendNode{ID: "node-1", Name: "worker-1", Address: "192.0.2.1:50051"}
		registry.nodeModel = &NodeModel{NodeID: "node-1", ModelName: "my-model"}
		factory = newFakeBackendClientFactory()
		factory.setClient("192.0.2.1:50051", &fakeBackendClient{healthy: true})
		adapter = NewModelRouterAdapter(NewSmartRouter(registry, SmartRouterOptions{ClientFactory: factory}))
	})

	It("asks the picked node once per request, with the id of the model file", func() {
		p := &recordingPuller{}
		adapter.SetPromptCachePuller(p)
		id, err := route(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(Equal("my-model"))
		Expect(p.calls).To(Equal([][2]string{{"node-1", promptcache.ModelID("dir/weights.gguf")}}))
	})

	It("keeps the replica of a request that waits for its pull reserved when another request is routed", func() {
		released := func() int {
			registry.mu.Lock()
			defer registry.mu.Unlock()
			return registry.decrementCalled["node-1:my-model"]
		}
		p := &recordingPuller{}
		p.during = func() {
			p.during = nil
			_, err := route(context.Background())
			Expect(err).ToNot(HaveOccurred())
			Consistently(released, "100ms").Should(BeZero())
		}
		adapter.SetPromptCachePuller(p)
		_, err := route(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(p.calls).To(HaveLen(2))
	})

	It("asks no node when the routing fails", func() {
		p := &recordingPuller{}
		adapter.SetPromptCachePuller(p)
		registry.node, registry.nodeModel = nil, nil
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(errors.New("over"))
		_, err := route(ctx)
		Expect(err).To(HaveOccurred())
		Expect(p.calls).To(BeEmpty())
	})

	// The router of these specs has nothing to load a model with, so a load
	// would fail the route.
	It("picks the same node with and without candidates, and loads nothing", func() {
		for _, entries := range [][]workerctl.PromptCacheEntryRef{nil, {{Backend: "llama-cpp", ModelDir: "d", Name: "n"}}} {
			c := &staticCandidates{entries: entries}
			sender := &recordingPullSender{}
			adapter.SetPromptCachePuller(promptcachesvc.NewPuller(c, sender, func() bool { return true },
				func(context.Context) (int64, error) { return 0, nil }))
			holder := distributedhdr.NewHolder()
			ctx := distributedhdr.WithHolder(context.Background(), holder)
			ctx = distributedhdr.WithPromptCacheHint(ctx, distributedhdr.PromptCacheHint{NSID: "ns"})
			_, err := route(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(distributedhdr.Load(holder)).To(Equal("node-1"))
			Expect(c.models).To(Equal([]string{promptcache.ModelID("dir/weights.gguf")}))
			Expect(sender.nodes).To(HaveLen(len(entries)))
		}
	})
})

type recordingPullSender struct{ nodes []string }

func (s *recordingPullSender) PromptCachePull(_ context.Context, nodeID string, _ workerctl.PromptCachePullRequest, _ time.Duration) (*workerctl.PromptCachePullReply, error) {
	s.nodes = append(s.nodes, nodeID)
	return &workerctl.PromptCachePullReply{Outcome: "background"}, nil
}
