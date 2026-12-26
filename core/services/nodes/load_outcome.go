package nodes

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
)

// LoadOutcomeEvent is the end of one load of a model on a worker.
type LoadOutcomeEvent struct {
	Model     string
	NodeID    string
	NodeName  string
	Replica   int
	Backend   string
	StartedAt time.Time
	// Err is nil when the model loaded.
	Err error
}

// SetLoadOutcomeHook sets a function that hears the end of each load this
// router runs on a worker. It runs on the goroutine of the load, so it must not
// block. nil removes it.
func (r *SmartRouter) SetLoadOutcomeHook(f func(LoadOutcomeEvent)) {
	if f == nil {
		r.onLoadOutcome.Store(nil)
		return
	}
	r.onLoadOutcome.Store(&f)
}

// announceLoadOutcome reports a load that ended on node. A load with no node
// was never tried on a worker, so it has no outcome.
func (r *SmartRouter) announceLoadOutcome(ctx context.Context, node *BackendNode, modelName, backendType string, replica int, started time.Time, err error) {
	f := r.onLoadOutcome.Load()
	if f == nil || node == nil || (err != nil && loadGivenUp(ctx, err)) {
		return
	}
	(*f)(LoadOutcomeEvent{Model: modelName, NodeID: node.ID, NodeName: node.Name, Replica: replica, Backend: backendType, StartedAt: started, Err: err})
}

// loadGivenUp reports whether the load ended because nobody wants it any more:
// an administrator cancelled it, its configuration changed, or another attempt
// owns it. That says nothing about whether the model can load on the worker.
func loadGivenUp(ctx context.Context, err error) bool {
	if errors.Is(err, ErrStaleModelConfigRevision) || errors.Is(err, ErrStaleLoadJob) || errors.Is(err, ErrLoadInProgress) || errors.Is(context.Cause(ctx), ErrLoadLeaseExpired) {
		return true
	}
	// The cause tells a cancel from a budget that ran out: both cancel ctx.
	cause := context.Cause(ctx)
	if loadPhaseTimeout(ctx) != nil || errors.Is(cause, ErrLoadOperationLost) || errors.Is(cause, context.DeadlineExceeded) {
		return false
	}
	if cause != nil || errors.Is(err, context.Canceled) {
		return true
	}
	code, ok := wrappedGRPCCode(err)
	return ok && code == codes.Canceled
}
