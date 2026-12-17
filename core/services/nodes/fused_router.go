package nodes

import (
	"context"
	"errors"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
)

// NewFusedRouter wraps the worker router so the local_inference setting
// decides what happens when no worker can take a load. The placement is read
// on every call, so changing the setting needs no restart.
//
// With placement disabled the inner router is used as is: no eligible worker
// stays an error (HTTP 503). Otherwise "no eligible worker" is reported as
// model.ErrFallbackLocal and the loader serves the model on this machine. A
// worker that was picked and failed to load surfaces its own error: it is not
// retried locally, because the frontend would hide a broken worker.
func NewFusedRouter(inner model.ModelRouter, placement func() model.Placement) model.ModelRouter {
	return func(ctx context.Context, backend, modelID, modelName, modelFile string,
		configRevision string, opts *pb.ModelOptions, parallel bool) (*model.Model, error) {
		m, err := inner(ctx, backend, modelID, modelName, modelFile, configRevision, opts, parallel)
		if err == nil || placement() == model.PlacementDisabled {
			return m, err
		}
		if noEligibleWorker(err) {
			return nil, model.ErrFallbackLocal
		}
		return m, err
	}
}

// noEligibleWorker is true for the "nothing to place on" outcomes. A rule that
// pins the model to nodes is an operator decision and is never overridden.
func noEligibleWorker(err error) bool {
	return errors.Is(err, ErrNoAvailableNodes) &&
		!errors.Is(err, ErrSchedulingRuleUnavailable) && !errors.Is(err, ErrNodeShuttingDown)
}
