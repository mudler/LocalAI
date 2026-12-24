package nodes

import (
	"context"
	"errors"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// NewFusedRouter wraps the worker router so the local_inference setting
// decides what happens when no worker can take a load. The placement is read
// on every call, so changing the setting needs no restart.
//
// With placement disabled the inner router is used as is: no available node
// stays an error (HTTP 503). With auto, the router error becomes a request to
// serve the model on this machine (model.ErrFallbackLocal) only when the
// router found no node and noWorker confirms it from the state of the
// cluster. Every other error is returned as is: a worker that failed to load,
// a full or busy cluster, a load in progress and a scheduling rule are not
// reasons to load the model on the frontend.
func NewFusedRouter(inner model.ModelRouter, placement func() model.Placement, noWorker func(ctx context.Context, modelID string) bool) model.ModelRouter {
	return func(ctx context.Context, backend, modelID, modelName, modelFile string,
		configRevision string, opts *pb.ModelOptions, parallel bool) (*model.Model, error) {
		m, err := inner(ctx, backend, modelID, modelName, modelFile, configRevision, opts, parallel)
		if err == nil || placement() != model.PlacementAuto {
			return m, err
		}
		if !errors.Is(err, ErrNoAvailableNodes) || ctx.Err() != nil {
			return m, err
		}
		// The key of the scheduling rules, as in SmartRouter.Route.
		key := modelID
		if key == "" {
			key = modelName
		}
		if !noWorker(ctx, key) {
			return m, err
		}
		return nil, model.FallbackLocal(err)
	}
}

// fallbackRegistry is the cluster state that NoWorkerCanServe reads.
type fallbackRegistry interface {
	List(ctx context.Context) ([]BackendNode, error)
	GetGoverningScheduling(ctx context.Context, modelName string) (*ModelSchedulingConfig, error)
}

// NoWorkerCanServe returns the check that allows a local fallback for a
// model. ErrNoAvailableNodes alone does not: the router wraps it for a
// selector that matches no node, for model swap off, for a model that does
// not fit, for busy models and for a load in progress, and in each of those
// the operator or the cluster already decided where the model goes.
//
// The check is true only when no scheduling rule governs the model and no
// backend node serves: none is healthy or draining (a draining node still
// serves its models). A rule always wins, also one without a node selector:
// the frontend is not a node that a rule can name. State that cannot be read
// is not evidence that the cluster is empty, so it answers false.
func NoWorkerCanServe(reg fallbackRegistry) func(ctx context.Context, modelID string) bool {
	return func(ctx context.Context, modelID string) bool {
		rule, err := reg.GetGoverningScheduling(ctx, modelID)
		if err != nil {
			xlog.Debug("No local fallback: the scheduling rule cannot be read", "model", modelID, "error", err)
			return false
		}
		if rule != nil {
			return false
		}
		nodes, err := reg.List(ctx)
		if err != nil {
			xlog.Debug("No local fallback: the nodes cannot be listed", "model", modelID, "error", err)
			return false
		}
		for _, n := range nodes {
			if n.NodeType == NodeTypeBackend && (n.Status == StatusHealthy || n.Status == StatusDraining) {
				return false
			}
		}
		return true
	}
}
