package nodes

import (
	"context"
	"errors"
	"fmt"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fusedCall runs one route through the fused router. noWorker is the answer
// of the cluster state gate.
func fusedCall(inner error, p model.Placement, noWorker bool) error {
	r := NewFusedRouter(func(context.Context, string, string, string, string, string, *pb.ModelOptions, bool) (*model.Model, error) {
		return nil, inner
	}, func() model.Placement { return p }, func(context.Context, string) bool { return noWorker })
	_, err := r(context.Background(), "b", "id", "name", "file", "", nil, false)
	return err
}

// fakeFallbackRegistry is the cluster state that NoWorkerCanServe reads.
type fakeFallbackRegistry struct {
	nodes   []BackendNode
	listErr error
	rule    *ModelSchedulingConfig
	ruleErr error
}

func (f *fakeFallbackRegistry) List(context.Context) ([]BackendNode, error) {
	return f.nodes, f.listErr
}

func (f *fakeFallbackRegistry) GetGoverningScheduling(context.Context, string) (*ModelSchedulingConfig, error) {
	return f.rule, f.ruleErr
}

var _ = Describe("FusedRouter", func() {
	none := fmt.Errorf("no healthy nodes available: %w", ErrNoAvailableNodes)
	loadFail := errors.New("worker failed to load model")

	Context("auto", func() {
		It("falls back locally when the cluster has no worker for the model", func() {
			err := fusedCall(none, model.PlacementAuto, true)
			Expect(errors.Is(err, model.ErrFallbackLocal)).To(BeTrue())
		})

		It("keeps the router error in the fallback signal", func() {
			// A frontend that cannot serve the model returns this error as is,
			// and the HTTP layer needs ErrNoAvailableNodes for its 503.
			err := fusedCall(none, model.PlacementAuto, true)
			Expect(errors.Is(err, ErrNoAvailableNodes)).To(BeTrue())
			Expect(err.Error()).To(Equal(none.Error()))
		})

		It("surfaces a worker load failure", func() {
			Expect(fusedCall(loadFail, model.PlacementAuto, true)).To(MatchError(loadFail))
		})

		It("passes success through", func() {
			Expect(fusedCall(nil, model.PlacementAuto, true)).To(Succeed())
		})

		// The error shapes are those of the sites that build them. Each one is
		// an operator decision or a state that needs a serving node, so the
		// gate answers false for it on a real cluster.
		DescribeTable("does not fall back while a worker or a rule exists",
			func(inner error) {
				err := fusedCall(inner, model.PlacementAuto, false)
				Expect(errors.Is(err, model.ErrFallbackLocal)).To(BeFalse())
				Expect(errors.Is(err, ErrNoAvailableNodes)).To(BeTrue())
			},
			Entry("a rule whose selector matches no healthy node",
				fmt.Errorf("no healthy nodes match selector for model %s: %s: %w", "m", `{"gpu":"a"}`, ErrNoAvailableNodes)),
			Entry("a rule whose selector cannot be parsed",
				fmt.Errorf("the node selector of the rule that governs %s cannot be parsed (%v): %w", "m", errors.New("x"), ErrNoAvailableNodes)),
			Entry("a rule that cannot be read",
				fmt.Errorf("%w for %s (%v): %w", ErrSchedulingRuleUnavailable, "m", errors.New("x"), ErrNoAvailableNodes)),
			Entry("the model already loading on every allowed node",
				fmt.Errorf("%w: %w", ErrLoadInProgress, ErrNoAvailableNodes)),
			Entry("model swap off and every node full",
				fmt.Errorf("%w for %s (%s): %w", ErrModelSwapDisabled, "m", "why", ErrNoAvailableNodes)),
			Entry("no node with enough memory",
				fmt.Errorf("%w for model %s (needs about %s): %w", ErrInsufficientMemory, "m", "1 GiB", ErrNoAvailableNodes)),
			Entry("every model busy",
				fmt.Errorf("no healthy nodes available: %w", errors.Join(ErrEvictionBusy, ErrNoAvailableNodes))),
			Entry("a node that shuts down",
				fmt.Errorf("%w: node %s: %w", ErrNodeShuttingDown, "n", ErrNoAvailableNodes)),
		)
	})

	It("returns the router error without a local fallback when disabled", func() {
		err := fusedCall(none, model.PlacementDisabled, true)
		Expect(err).To(MatchError(ErrNoAvailableNodes))
		Expect(errors.Is(err, model.ErrFallbackLocal)).To(BeFalse())
	})
})

var _ = Describe("NoWorkerCanServe", func() {
	ask := func(reg *fakeFallbackRegistry) bool {
		return NoWorkerCanServe(reg)(context.Background(), "m")
	}
	node := func(nodeType, status string) BackendNode {
		return BackendNode{NodeType: nodeType, Status: status}
	}

	It("is true for a cluster with no node and no rule", func() {
		Expect(ask(&fakeFallbackRegistry{})).To(BeTrue())
	})

	It("is true when every backend node is away", func() {
		Expect(ask(&fakeFallbackRegistry{nodes: []BackendNode{
			node(NodeTypeBackend, StatusOffline),
			node(NodeTypeBackend, StatusUnhealthy),
			node(NodeTypeBackend, StatusPending),
			node(NodeTypeAgent, StatusHealthy),
		}})).To(BeTrue())
	})

	DescribeTable("is false while a backend node serves",
		func(status string) {
			Expect(ask(&fakeFallbackRegistry{nodes: []BackendNode{node(NodeTypeBackend, status)}})).To(BeFalse())
		},
		Entry("healthy", StatusHealthy),
		Entry("draining", StatusDraining),
	)

	It("is false when a rule governs the model, also with every node away", func() {
		// The scenario of the review: the rule pins the model to nodes that
		// restart. The frontend is not one of them.
		Expect(ask(&fakeFallbackRegistry{rule: &ModelSchedulingConfig{NodeSelector: `{"gpu":"a"}`}})).To(BeFalse())
		Expect(ask(&fakeFallbackRegistry{rule: &ModelSchedulingConfig{MinReplicas: 1}})).To(BeFalse())
	})

	It("is false when the cluster state cannot be read", func() {
		Expect(ask(&fakeFallbackRegistry{ruleErr: errors.New("db down")})).To(BeFalse())
		Expect(ask(&fakeFallbackRegistry{listErr: errors.New("db down")})).To(BeFalse())
	})
})
