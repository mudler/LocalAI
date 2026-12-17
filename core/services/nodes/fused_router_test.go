package nodes

import (
	"context"
	"errors"
	"fmt"
	"testing"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
)

func fusedCall(inner error, p model.Placement) error {
	r := NewFusedRouter(func(context.Context, string, string, string, string, string, *pb.ModelOptions, bool) (*model.Model, error) {
		return nil, inner
	}, func() model.Placement { return p })
	_, err := r(context.Background(), "b", "id", "name", "file", "", nil, false)
	return err
}

func TestFusedRouter(t *testing.T) {
	none := fmt.Errorf("no healthy nodes available: %w", ErrNoAvailableNodes)
	rule := fmt.Errorf("%w: %w", ErrSchedulingRuleUnavailable, ErrNoAvailableNodes)
	loadFail := errors.New("worker failed to load model")

	for _, p := range []model.Placement{model.PlacementAuto, model.PlacementPreferred} {
		if err := fusedCall(none, p); !errors.Is(err, model.ErrFallbackLocal) {
			t.Errorf("%s: no worker should fall back locally, got %v", p, err)
		}
		if err := fusedCall(rule, p); errors.Is(err, model.ErrFallbackLocal) {
			t.Errorf("%s: a scheduling rule must not fall back locally", p)
		}
		if err := fusedCall(loadFail, p); !errors.Is(err, loadFail) {
			t.Errorf("%s: a worker load failure must surface, got %v", p, err)
		}
		if err := fusedCall(nil, p); err != nil {
			t.Errorf("%s: success must pass through, got %v", p, err)
		}
	}
	if err := fusedCall(none, model.PlacementDisabled); !errors.Is(err, ErrNoAvailableNodes) || errors.Is(err, model.ErrFallbackLocal) {
		t.Errorf("disabled: want ErrNoAvailableNodes, got %v", err)
	}
}
