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

func fusedCall(inner error, p model.Placement) error {
	r := NewFusedRouter(func(context.Context, string, string, string, string, string, *pb.ModelOptions, bool) (*model.Model, error) {
		return nil, inner
	}, func() model.Placement { return p })
	_, err := r(context.Background(), "b", "id", "name", "file", "", nil, false)
	return err
}

var _ = Describe("FusedRouter", func() {
	none := fmt.Errorf("no healthy nodes available: %w", ErrNoAvailableNodes)
	rule := fmt.Errorf("%w: %w", ErrSchedulingRuleUnavailable, ErrNoAvailableNodes)
	loadFail := errors.New("worker failed to load model")

	for _, p := range []model.Placement{model.PlacementAuto, model.PlacementPreferred} {
		Context(string(p), func() {
			It("falls back locally when there is no worker", func() {
				Expect(fusedCall(none, p)).To(MatchError(model.ErrFallbackLocal))
			})
			It("does not fall back locally on a scheduling rule", func() {
				Expect(errors.Is(fusedCall(rule, p), model.ErrFallbackLocal)).To(BeFalse())
			})
			It("surfaces a worker load failure", func() {
				Expect(fusedCall(loadFail, p)).To(MatchError(loadFail))
			})
			It("passes success through", func() {
				Expect(fusedCall(nil, p)).To(Succeed())
			})
		})
	}

	It("returns ErrNoAvailableNodes without a local fallback when disabled", func() {
		err := fusedCall(none, model.PlacementDisabled)
		Expect(err).To(MatchError(ErrNoAvailableNodes))
		Expect(errors.Is(err, model.ErrFallbackLocal)).To(BeFalse())
	})
})
