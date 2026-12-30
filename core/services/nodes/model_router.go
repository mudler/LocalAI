package nodes

import (
	"context"
	"fmt"
	"sync"

	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// PromptCachePuller asks a picked node to fetch prompt cache entries before the
// inference of the request in ctx runs on it. It reports nothing: the request
// goes on whatever happened.
type PromptCachePuller interface {
	BeforeInference(ctx context.Context, nodeID, model16 string)
}

// ModelRouterAdapter wraps SmartRouter to provide a model.ModelRouter callback
// for the ModelLoader. When the ModelLoader needs to start a gRPC backend,
// it calls this adapter instead of starting a local process.
//
// The adapter:
//  1. Calls SmartRouter.Route() to find/load the model on a remote node
//     (SmartRouter pre-stages model files via FileStager in Route())
//  2. Returns a Model with a FileStagingClient-wrapped gRPC client
//  3. Tracks Release() functions for cleanup on model unload
type ModelRouterAdapter struct {
	router  *SmartRouter
	mu      sync.Mutex
	release map[string]func() // modelID -> Release() callback
	puller  PromptCachePuller
}

// NewModelRouterAdapter creates a new adapter.
func NewModelRouterAdapter(router *SmartRouter) *ModelRouterAdapter {
	return &ModelRouterAdapter{
		router:  router,
		release: make(map[string]func()),
	}
}

// SetPromptCachePuller sets what runs between the choice of the node and the
// inference. Nil turns it off.
func (a *ModelRouterAdapter) SetPromptCachePuller(p PromptCachePuller) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.puller = p
}

// Route implements the model.ModelRouter callback signature.
// It delegates to SmartRouter.Route() and returns a Model that wraps the
// remote gRPC client with file staging if configured.
func (a *ModelRouterAdapter) Route(ctx context.Context, backend, modelID, modelName, modelFile string,
	configRevision string, opts *pb.ModelOptions, parallel bool) (*model.Model, error) {

	backendType := backend

	// Set model file and name on opts — these are passed as function args
	// (like the local path in initializers.go) but not pre-set in gRPCOptions.
	if opts != nil {
		opts.Model = modelName
		opts.ModelFile = modelFile
	}

	// Route to a remote node (SmartRouter handles model pre-staging via FileStager)
	// Pass modelID so the DB tracks models by their logical ID, not the file path
	result, err := a.router.Route(ctx, modelID, modelName, backendType, configRevision, opts, parallel)
	if err != nil {
		return nil, fmt.Errorf("routing model %s: %w", modelName, err)
	}

	// After the choice, so the cluster copy never changes the rank of a node
	// nor loads a model. Before the release function is stored: the next
	// request for the model calls the stored one, which would free the replica
	// while this request still waits for its pull.
	a.mu.Lock()
	puller := a.puller
	a.mu.Unlock()
	if puller != nil {
		puller.BeforeInference(ctx, result.Node.ID, promptcache.ModelID(modelName))
	}

	// Store release function for cleanup on unload
	a.mu.Lock()
	if oldRelease, ok := a.release[modelID]; ok {
		go oldRelease() // clean up previous route in background
	}
	a.release[modelID] = result.Release
	a.mu.Unlock()

	// The client from Route is already a grpc.Backend.
	// If file staging is configured, it's already wrapped with FileStagingClient
	// by SmartRouter. Use NewModelWithClient so the wrapper is preserved when
	// the ModelLoader returns this model on subsequent requests.
	m := model.NewModelWithClient(modelID, result.Node.Address, result.Client)

	// Publish the picked node ID into the per-request holder attached to
	// ctx (by middleware.ExposeNodeHeader). No-op when the holder is
	// absent - e.g. health-check probes, watchdog reloads or any path that
	// did not flow through the HTTP middleware. The response writer
	// wrapper reads this on the first byte to set X-LocalAI-Node, so
	// attribution is exact for the request that triggered THIS Route call,
	// even when several requests for the same modelID are being routed
	// concurrently to different replicas.
	distributedhdr.Stamp(ctx, result.Node.ID)

	xlog.Info("Model routed to remote node", "model", modelName, "node", result.Node.Name, "address", result.Node.Address)
	return m, nil
}

// ReleaseModel releases the in-flight counter for a model.
// Called when the model is unloaded.
func (a *ModelRouterAdapter) ReleaseModel(modelID string) {
	a.mu.Lock()
	release, ok := a.release[modelID]
	if ok {
		delete(a.release, modelID)
	}
	a.mu.Unlock()

	if ok && release != nil {
		release()
	}
}

// AsModelRouter returns a model.ModelRouter function suitable for ModelLoader.SetModelRouter().
func (a *ModelRouterAdapter) AsModelRouter() model.ModelRouter {
	return a.Route
}
