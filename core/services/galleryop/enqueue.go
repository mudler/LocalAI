package galleryop

import (
	"cmp"
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// PhaseQueued is the phase (and the status message) an operation carries
// between admission (the HTTP handler minting the job ID) and the moment the
// worker starts it.
//
// It is the ONLY signal for "this op has not started yet". A missing status is
// not one: markQueued publishes a status at admission, so an op that is queued
// behind a running install has a status for its whole queued life.
const PhaseQueued = "queued"

// IsQueued reports whether the operation is still waiting for the gallery
// worker to pick it up. Nil-safe so callers holding a status that may not
// exist can ask without a guard of their own.
func (o *OpStatus) IsQueued() bool {
	return o != nil && !o.Processed && o.Phase == PhaseQueued
}

// EnqueueModelOp admits a model operation: it registers a queryable "queued"
// status for op.ID and then hands the op to the gallery worker.
//
// Why the status is written here and not in modelHandler: the gallery channels
// are unbuffered and the worker processes one operation at a time, so an op
// submitted while another install is downloading sits in a blocked send for as
// long as that install takes. The admission handlers return HTTP 200 with the
// job ID immediately, so for that whole window the client held an ID that
// GET /models/jobs/<id> answered with "could not find any status for ID" and
// GET /models/jobs did not list at all — the endpoint reported success for work
// nothing could observe. Writing the status before the send makes the job
// queryable from the instant its ID is handed out.
//
// Delivery is asynchronous on purpose: a direct send would block the HTTP
// handler for the entire duration of the in-flight install (observed as a
// request that never gets a response while /readyz stays green).
func (g *GalleryService) EnqueueModelOp(op ManagementOp[gallery.GalleryModel, gallery.ModelConfig]) {
	if op.ID != "" && op.Req.Name != "" {
		g.Lock()
		g.requested[op.ID] = op.Req.Name
		g.Unlock()
	}
	if op.ModelUpgrade != nil && op.Origin == (Origin{}) {
		op.Origin = op.ModelUpgrade.Origin
	}
	if op.Context == nil && op.ID != "" {
		// Queued operations say that they can be cancelled; this is what
		// makes it true.
		op.Context, op.CancelFunc, op.PauseFunc = NewUserCancellableContext(context.Background())
		g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
	}
	g.rememberInstallRequest(op)
	if !op.resumed {
		c := changeOf(&op, ChangeModel)
		c.InstalledAs = op.Req.Name
		if c.Element == "" {
			// An install from the URL of a model file, by the API.
			c.Element, c.Imported = cmp.Or(op.Req.Name, op.Req.URL), true
		}
		if op.GalleryElement != nil && op.GalleryElement.Name != "" {
			c.InstalledAs = op.GalleryElement.Name
		}
		g.StartChange(c)
	}
	g.markQueued(op.ID, op.GalleryElementName, OpStatus{
		Deletion: op.Delete, Upgrade: op.Upgrade, Rollback: op.Rollback, Pausable: pausable(&op, g.changeStore()),
	})
	go func() {
		select {
		case g.ModelGalleryChannel <- op:
		case <-enqueueContext(op.Context).Done():
			g.abandonQueued(op.ID, op.GalleryElementName)
		}
	}()
}

// EnqueueBackendOp is the BackendGalleryChannel sibling of EnqueueModelOp.
// Same rationale — see that comment.
func (g *GalleryService) EnqueueBackendOp(op ManagementOp[gallery.GalleryBackend, any]) {
	resolveBrandNames(&op)
	if op.Context == nil && op.ID != "" {
		op.Context, op.CancelFunc, op.PauseFunc = NewUserCancellableContext(context.Background())
		g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
	}
	g.StartChange(changeOf(&op, ChangeBackend))
	g.markQueued(op.ID, op.GalleryElementName, OpStatus{Deletion: op.Delete, Upgrade: op.Upgrade, Rollback: op.Rollback})
	go func() {
		select {
		case g.BackendGalleryChannel <- op:
		case <-enqueueContext(op.Context).Done():
			g.abandonQueued(op.ID, op.GalleryElementName)
		}
	}()
}

// enqueueContext gives the delivery goroutine something to select on. Ops
// submitted without a context (the /models/apply path) simply wait for the
// worker; ops that carry one (every UI path) are released the moment the
// operation is cancelled, so cancelling a still-queued op no longer strands
// the goroutine on a send that will never be received.
func enqueueContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// markQueued publishes the pre-worker status for an admitted operation.
//
// Cancellable is unconditional here, removals included, which is the opposite
// way round from the running phase (see the handler-entry writes in models.go
// and backends.go). The asymmetry is real: cancelling a queued op releases the
// delivery goroutine above and abandonQueued retires it, so the worker never
// sees it and nothing is touched, so it is safe and effective for a removal as
// it is for an install. It is once the worker starts a removal that cancelling
// becomes impossible, because DeleteModel and DeleteBackend take no context.
// Reporting a queued removal as uncancellable hid the Cancel button in the one
// window where it would have worked.
//
// st says what the operation is: a removal, an upgrade, a roll back, and
// whether it can be paused.
func (g *GalleryService) markQueued(id, elementName string, st OpStatus) {
	if id == "" {
		return
	}
	st.Message, st.Phase, st.GalleryElementName, st.Cancellable = PhaseQueued, PhaseQueued, elementName, true
	g.UpdateStatus(id, &st)
}

// abandonQueued turns a queued operation that the worker never accepted into a
// terminal failure. Without it the op keeps claiming it is waiting to start
// while the goroutine that was supposed to deliver it is gone, which is the
// same phantom-operation shape as an op orphaned by a replica restart.
//
// A status that already reached a terminal state (a concurrent cancel is the
// common case) wins: we must not overwrite "cancelled" with a generic failure.
func (g *GalleryService) abandonQueued(id, elementName string) {
	if id == "" {
		return
	}
	g.Lock()
	if st, ok := g.statuses[id]; ok && st.Processed {
		g.Unlock()
		return
	}
	g.Unlock()

	xlog.Warn("Gallery operation was never picked up by the worker", "op_id", id, "element", elementName)
	g.UpdateStatus(id, &OpStatus{
		Processed:          true,
		Error:              fmt.Errorf("operation was cancelled before the gallery worker could start it"),
		Message:            "error: operation was cancelled before the gallery worker could start it",
		GalleryElementName: elementName,
	})
}

// EnqueueModelUpgrade queues the upgrade of an installed model and returns its
// operation id. Like an install, the operation can be cancelled from
// /api/operations while it can still leave the old version untouched. The
// REST route and the assistant both queue upgrades here.
func (g *GalleryService) EnqueueModelUpgrade(name string, opts ModelUpgradeOptions) (string, error) {
	id, err := uuid.NewUUID()
	if err != nil {
		return "", err
	}
	uid := id.String()
	ctx, cancel, pause := NewUserCancellableContext(context.Background())
	g.StoreCancellationActions(uid, cancel, pause)
	g.EnqueueModelOp(ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		ID: uid, GalleryElementName: name, Upgrade: true, Rollback: opts.Rollback, InRun: opts.InRun, Context: ctx, CancelFunc: cancel, PauseFunc: pause,
		ModelUpgrade: &opts,
	})
	return uid, nil
}

// rememberInstallRequest keeps what an install asked for, so RetryRequest can
// replay it. Deletes and upgrades have their own retry paths and are not kept.
// The cancellation context belongs to the run, not the request, and is dropped.
func (g *GalleryService) rememberInstallRequest(op ManagementOp[gallery.GalleryModel, gallery.ModelConfig]) {
	if op.ID == "" || op.Delete || op.Upgrade {
		return
	}
	op.Context, op.CancelFunc, op.PauseFunc = nil, nil, nil
	g.Lock()
	g.installRequests[op.ID] = op
	g.Unlock()
}

// RetryRequest returns the install request stored for a failed model
// operation, ready to enqueue under a new ID: the gallery element or name, the
// variant, the overrides and, for a URL or URI import, the config it resolved
// with the URLs it downloads from. ok is false when nothing is stored (the
// operation is not a model install, has not failed, or predates the request).
func (g *GalleryService) RetryRequest(jobID string) (op ManagementOp[gallery.GalleryModel, gallery.ModelConfig], ok bool) {
	g.Lock()
	defer g.Unlock()
	if s := g.statuses[jobID]; s == nil || !s.Processed || s.Error == nil {
		return op, false
	}
	op, ok = g.installRequests[jobID]
	return op, ok
}

// ForgetInstallRequest drops the request stored for jobID.
func (g *GalleryService) ForgetInstallRequest(jobID string) {
	g.Lock()
	delete(g.installRequests, jobID)
	g.Unlock()
}

// resolveBrandNames makes a queued backend operation name the backend id: the
// name is kept in the operation status and sent to workers.
func resolveBrandNames(op *ManagementOp[gallery.GalleryBackend, any]) {
	op.GalleryElementName = model.ResolveBrandName(op.GalleryElementName)
	op.ExternalName = model.ResolveBrandName(op.ExternalName)
	op.ExternalAlias = model.ResolveBrandName(op.ExternalAlias)
}
