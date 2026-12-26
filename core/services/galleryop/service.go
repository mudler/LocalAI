package galleryop

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

type GalleryService struct {
	appConfig *config.ApplicationConfig
	sync.Mutex
	ModelGalleryChannel   chan ManagementOp[gallery.GalleryModel, gallery.ModelConfig]
	BackendGalleryChannel chan ManagementOp[gallery.GalleryBackend, any]

	modelLoader    *model.ModelLoader
	modelManager   ModelManager
	backendManager BackendManager
	statuses       map[string]*OpStatus
	// requested is the install name a model operation asks for, by ID, when
	// it is not the element: HasUnfinished reads it.
	requested map[string]string
	// installRequests is the model install request of each operation, by ID,
	// kept so a failed install can be replayed as it was asked: a URL or URI
	// import has no gallery entry to look up again. DeleteUUID forgets it.
	installRequests map[string]ManagementOp[gallery.GalleryModel, gallery.ModelConfig]
	cancellations   map[string]cancellationActions
	// changeLog keeps the installs, removals and updates; nil keeps none.
	// changes are the ones this process runs, by job. Distributed mode: the
	// rows are the shared state, this map is per instance.
	changeLog *distributed.ChangeLogStore
	changes   map[string]Change
	// changeRetention is what RunChangeLog was given.
	changeRetention *ChangeRetention
	// modelUpgrader runs model upgrade operations; nil until wired.
	modelUpgrader ModelUpgrader
	// modelLock is the cluster-wide lock of one model, taken around the
	// commit of an install; nil (standalone) takes none.
	modelLock gallery.ModelLock
	// spaceReserver makes room before an install downloads; nil makes none.
	spaceReserver gallery.SpaceReserver
	// spaceReserverGate tells whether spaceReserver is on. Nil means always.
	spaceReserverGate gallery.SpaceReserverGate

	// backendScheduler runs backend operations; set by Start.
	backendScheduler *opScheduler
	// modelScheduler runs model operations; set by Start.
	modelScheduler *opScheduler

	// configLoader and systemState are what Start was given. DeleteModelNow
	// needs them to run a delete outside the queue.
	configLoader *config.ModelConfigLoader
	systemState  *system.SystemState

	// Distributed mode (nil when not in distributed mode).
	// natsClient is a messaging.Broadcaster (Publisher + Subscribe)
	// when wired by the distributed startup path; broadcastSubs holds the
	// progress + cancel subscriptions opened by SubscribeBroadcasts.
	natsClient    messaging.Broadcaster
	galleryStore  *distributed.GalleryStore
	broadcastSubs []messaging.Subscription

	// OnBackendOpCompleted is fired after every successful install/upgrade/delete
	// on the backend channel. The Application wires this to UpgradeChecker.TriggerCheck
	// so `/api/backends/upgrades` stops surfacing a backend as upgradeable the moment
	// the worker finishes — previously the cache only refreshed on the 6-hour tick,
	// making manual upgrades look like they failed even when they hadn't.
	//
	// In distributed mode the same hook also fires on peer replicas via the
	// SubjectCacheInvalidateBackends subscriber, so every replica's
	// UpgradeChecker stays in sync.
	OnBackendOpCompleted func()

	// OnOpFinished is fired once on the frontend that ran a model or backend
	// operation, when it reached a terminal state: completed, failed or
	// cancelled. The Application wires it to the notification center. It runs
	// off the worker goroutine, and never for an operation with no ID (the
	// automatic update passes call the managers directly).
	OnOpFinished func(OpResult)

	// OnModelsChanged is fired on peer replicas when SOMEONE else publishes
	// SubjectCacheInvalidateModels. The Application wires this to
	// ModelConfigLoader.LoadModelConfigsFromPath so a chat completion that
	// load-balances onto this replica can find the just-installed model.
	// The originating replica reloads inline (models.go) so it does not need
	// the hook.
	OnModelsChanged        func(messaging.CacheInvalidateEvent)
	modelRevisionLifecycle interface {
		ApplyConfigRevisions(context.Context, []config.ModelConfigRevisionTransition) (int, error)
	}
}

// SetModelRevisionLifecycle wires the distributed config-generation boundary
// into gallery deletion without coupling gallery operations to node internals.
func (g *GalleryService) SetModelRevisionLifecycle(lifecycle interface {
	ApplyConfigRevisions(context.Context, []config.ModelConfigRevisionTransition) (int, error)
}) {
	g.Lock()
	defer g.Unlock()
	g.modelRevisionLifecycle = lifecycle
}

func NewGalleryService(appConfig *config.ApplicationConfig, ml *model.ModelLoader) *GalleryService {
	return &GalleryService{
		appConfig:             appConfig,
		ModelGalleryChannel:   make(chan ManagementOp[gallery.GalleryModel, gallery.ModelConfig]),
		BackendGalleryChannel: make(chan ManagementOp[gallery.GalleryBackend, any]),
		modelLoader:           ml,
		modelManager:          NewLocalModelManager(appConfig, ml),
		backendManager:        NewLocalBackendManager(appConfig, ml),
		statuses:              make(map[string]*OpStatus),
		requested:             make(map[string]string),
		installRequests:       make(map[string]ManagementOp[gallery.GalleryModel, gallery.ModelConfig]),
		cancellations:         make(map[string]cancellationActions),
		changes:               make(map[string]Change),
	}
}

// SetModelManager replaces the model manager (e.g. with a distributed implementation).
func (g *GalleryService) SetModelManager(m ModelManager) {
	g.Lock()
	defer g.Unlock()
	g.modelManager = m
}

// SetBackendManager replaces the backend manager (e.g. with a distributed implementation).
func (g *GalleryService) SetBackendManager(b BackendManager) {
	g.Lock()
	defer g.Unlock()
	g.backendManager = b
}

// BackendManager returns the current backend manager. Callers like the
// periodic upgrade checker need this so they run CheckUpgrades through the
// distributed implementation (which asks workers) instead of the frontend's
// local filesystem — the latter is always empty in distributed deployments.
func (g *GalleryService) BackendManager() BackendManager {
	g.Lock()
	defer g.Unlock()
	return g.backendManager
}

// ModelArtifactMaterializer returns the controller-only acquisition capability
// used by startup paths that install gallery entries outside the operation loop.
func (g *GalleryService) ModelArtifactMaterializer() config.ArtifactMaterializer {
	if g == nil || g.appConfig == nil {
		return nil
	}
	return g.appConfig.ModelArtifactMaterializer
}

// SetNATSClient sets the NATS client for distributed progress publishing.
// Accepting a Broadcaster (vs. plain Publisher) lets
// SubscribeBroadcasts wire the wildcard subscriptions that keep peer
// replicas' statuses + cancellations in sync.
func (g *GalleryService) SetNATSClient(nc messaging.Broadcaster) {
	g.Lock()
	defer g.Unlock()
	g.natsClient = nc
}

// SetGalleryStore sets the PostgreSQL gallery store for distributed persistence.
func (g *GalleryService) SetGalleryStore(s *distributed.GalleryStore) {
	g.Lock()
	defer g.Unlock()
	g.galleryStore = s
}

// ListBackends returns installed backends via the backend manager.
// In standalone mode this checks the local filesystem; in distributed mode
// it aggregates from all healthy worker nodes.
func (g *GalleryService) ListBackends() (gallery.SystemBackends, error) {
	g.Lock()
	mgr := g.backendManager
	g.Unlock()
	return mgr.ListBackends()
}

// DeleteBackend delegates backend deletion to the backend manager, which in distributed
// mode fans out the deletion to worker nodes via NATS.
func (g *GalleryService) DeleteBackend(name string) error {
	g.Lock()
	mgr := g.backendManager
	g.Unlock()
	return mgr.DeleteBackend(model.ResolveBrandName(name))
}

// opWriteRejected reports whether next must not replace prev. A processed
// operation is terminal and absorbing: a handler error or a late progress tick
// that lands after a cancel (or after completion) would otherwise drop the
// Cancelled flag and persist "failed" or reopen the operation. The one write
// let through is a Processed+Cancelled update to an already cancelled
// operation, because the handler reports its own cancellation that way and
// the result is the same terminal state.
func opWriteRejected(prev, next *OpStatus) bool {
	if prev == nil || next == nil || !prev.Processed {
		return false
	}
	return !(prev.Cancelled && next.Cancelled && next.Processed)
}

// AddWarning attaches a warning to a running operation without touching the
// rest of its status. Later status updates keep it. A finished or unknown
// operation is left alone.
func (g *GalleryService) AddWarning(id, warning string) {
	g.Lock()
	defer g.Unlock()
	prev := g.statuses[id]
	if prev == nil || prev.Processed || warning == "" {
		return
	}
	next := *prev
	next.Warnings = append(append([]string(nil), prev.Warnings...), warning)
	g.statuses[id] = &next
}

func (g *GalleryService) UpdateStatus(s string, op *OpStatus) {
	if op != nil && op.Processed {
		g.finishChange(s, op)
	}
	g.Lock()
	if opWriteRejected(g.statuses[s], op) {
		g.Unlock()
		xlog.Debug("Ignoring status update on a finished gallery operation", "op_id", s)
		return
	}
	// Preserve any per-node entries already accumulated by UpdateNodeProgress:
	// the legacy progressCb path (used by the Phase 2 install bridge) calls
	// UpdateStatus with a fresh *OpStatus on every tick, which would otherwise
	// wipe the Nodes slice and leave the UI flickering between one node and
	// another. If the caller explicitly populates Nodes on the incoming op,
	// that wins; an empty Nodes slice on the incoming op is treated as "no
	// new per-node data" and the previous Nodes are carried forward.
	if op != nil {
		if prev := g.statuses[s]; prev != nil {
			if len(op.Nodes) == 0 && len(prev.Nodes) > 0 {
				op.Nodes = prev.Nodes
			}
			// A job is a delete or an install for its whole life. markQueued is
			// the only writer that knows which; every later status omits the
			// flag, so an unset value means "no new information", not "this is
			// an install".
			if !op.Deletion {
				op.Deletion = prev.Deletion
			}
			// Same for an upgrade: only admission knows it.
			if !op.Upgrade {
				op.Upgrade = prev.Upgrade
			}
			if !op.Rollback {
				op.Rollback = prev.Rollback
			}
			// And only admission knows whether an install can be paused.
			if !op.Pausable {
				op.Pausable = prev.Pausable
			}
			// Warnings are only ever added, never reset by a progress tick.
			if len(op.Warnings) == 0 {
				op.Warnings = prev.Warnings
			}
			// Running reports can omit the name. HasUnfinished needs it for
			// the whole life of the operation.
			if op.GalleryElementName == "" {
				op.GalleryElementName = prev.GalleryElementName
			}
		}
	}
	g.statuses[s] = op
	// Only a failure can be retried; an op that ended any other way needs its
	// request no longer.
	if op != nil && op.Processed && op.Error == nil {
		delete(g.installRequests, s)
	}
	store := g.galleryStore
	nc := g.natsClient
	g.Unlock()

	// I/O happens after Unlock. The NATS broadcast loops back into our own
	// wildcard subscriber (mergeStatus), which would deadlock on this mutex
	// if we still held it. Holding the lock across a PostgreSQL round-trip
	// would also stall every concurrent reader on each progress tick.
	if store != nil && op != nil {
		if op.Processed {
			status, errMsg := "completed", ""
			if op.Error != nil {
				status = "failed"
				errMsg = op.Error.Error()
			}
			if op.Cancelled {
				status = "cancelled"
			}
			if err := store.UpdateStatusWithOutcome(s, status, errMsg, distributed.OperationOutcome{
				ErrorKey: op.ErrorKey, RolledBack: op.RolledBack, Unconfirmed: op.Unconfirmed,
			}); err != nil {
				xlog.Warn("Failed to persist gallery operation status", "op_id", s, "error", err)
			}
		} else {
			if err := store.UpdateProgress(s, op.Progress, op.Message, op.DownloadedFileSize, op.Cancellable,
				distributed.OperationProgressDetails{
					Phase: op.Phase, CurrentBytes: op.CurrentBytes, TotalBytes: op.TotalBytes,
				}); err != nil {
				xlog.Warn("Failed to persist gallery operation progress", "op_id", s, "error", err)
			}
		}
	}

	// Publish progress to NATS in distributed mode. The payload wraps the
	// OpStatus with the opID so peer replicas reading the wildcard subject
	// don't need to parse it back out of the NATS subject string.
	if nc != nil {
		if err := nc.Publish(messaging.SubjectGalleryProgress(s), GalleryProgressEvent{
			JobID:  s,
			Status: op,
		}); err != nil {
			xlog.Warn("Failed to broadcast gallery progress", "op_id", s, "error", err)
		}
	}
}

// publishCacheInvalidate broadcasts a cache invalidation event so peer
// replicas refresh whatever in-memory state mirrors disk. No-op when
// natsClient is not wired (standalone mode).
func (g *GalleryService) publishCacheInvalidate(subject string, evt messaging.CacheInvalidateEvent) {
	g.Lock()
	nc := g.natsClient
	g.Unlock()
	if nc == nil {
		return
	}
	if err := nc.Publish(subject, evt); err != nil {
		xlog.Warn("Failed to broadcast cache invalidation", "subject", subject, "error", err)
	}
}

// BroadcastModelsChanged notifies peer replicas that a model config was
// created, edited, or removed out-of-band of the gallery install/delete
// channel (e.g. the admin /models/edit, /models/import and
// /models/toggle-state endpoints, which write the YAML and reload only the
// local in-memory loader). Peers receive it via OnModelsChanged and refresh
// their own ModelConfigLoader so a request load-balanced to any replica sees
// the same config. No-op in standalone mode (no NATS client).
//
// op is "install" for a create/edit (the element must be (re)loaded from
// disk) or "delete" for a removal (the element must be pruned from memory,
// which a reload-from-path cannot do because the loader is additive).
func (g *GalleryService) BroadcastModelsChanged(element, op string) {
	g.BroadcastModelsChangedRevision(element, op, "")
}

// BroadcastModelsChangedRevision includes the accepted semantic generation so
// peers can apply the same registry transition idempotently.
func (g *GalleryService) BroadcastModelsChangedRevision(element, op, configRevision string) {
	g.publishCacheInvalidate(messaging.SubjectCacheInvalidateModels, messaging.CacheInvalidateEvent{
		Element:        element,
		Op:             op,
		ConfigRevision: configRevision,
	})
}

// mergeStatus is the broadcast-side merge: it updates the in-memory map from
// a peer's GalleryProgressEvent without re-publishing to NATS or re-writing
// to PostgreSQL. UpdateStatus is the local-write entry point and does both;
// mergeStatus is what the wildcard subscriber calls. Splitting them avoids
// an echo loop (replica publishes → its own subscriber receives → mergeStatus
// silently re-applies → no second publish).
func (g *GalleryService) mergeStatus(opID string, op *OpStatus) {
	if op == nil {
		return
	}
	g.Lock()
	defer g.Unlock()
	if opWriteRejected(g.statuses[opID], op) {
		return
	}
	if len(op.Nodes) == 0 {
		if prev := g.statuses[opID]; prev != nil && len(prev.Nodes) > 0 {
			op.Nodes = prev.Nodes
		}
	}
	g.statuses[opID] = op
}

// UpdateNodeProgress merges a per-node progress tick into OpStatus.Nodes,
// keyed by nodeID, and mirrors the latest values into the aggregate
// Progress / FileName / DownloadedFileSize / TotalFileSize / Message
// fields so the legacy single-bar OperationsBar view keeps working
// unchanged alongside the new per-node breakdown.
//
// We deliberately do NOT delegate the aggregate mirror to UpdateStatus
// here: UpdateStatus overwrites the entire OpStatus, which would clobber
// the Nodes slice we just merged into. Doing the merge + mirror under a
// single lock keeps both views consistent and concurrent-safe.
func (g *GalleryService) UpdateNodeProgress(opID, nodeID string, np NodeProgress) {
	g.Lock()
	defer g.Unlock()
	status := g.statuses[opID]
	if status == nil {
		status = &OpStatus{}
		g.statuses[opID] = status
	}
	if status.Processed {
		return
	}
	merged := false
	for i := range status.Nodes {
		if status.Nodes[i].NodeID == nodeID {
			status.Nodes[i] = np
			merged = true
			break
		}
	}
	if !merged {
		status.Nodes = append(status.Nodes, np)
	}

	// Mirror the latest tick into the legacy aggregate fields so the
	// existing single-bar UI keeps rendering meaningful progress.
	status.FileName = np.FileName
	status.Progress = np.Percentage
	status.DownloadedFileSize = np.Current
	status.TotalFileSize = np.Total
	if np.Phase != "" {
		status.Message = np.Phase
	}
}

func (g *GalleryService) GetStatus(s string) *OpStatus {
	g.Lock()
	defer g.Unlock()

	return g.statuses[s]
}

// GetAllStatus returns a snapshot of every operation status. Callers encode it
// after the lock is released while workers keep writing progress, so neither
// the map nor the statuses it holds may be the live ones.
func (g *GalleryService) GetAllStatus() map[string]*OpStatus {
	g.Lock()
	defer g.Unlock()

	all := make(map[string]*OpStatus, len(g.statuses))
	for id, s := range g.statuses {
		if s == nil {
			all[id] = nil
			continue
		}
		c := *s
		c.Nodes = slices.Clone(s.Nodes)
		c.Warnings = slices.Clone(s.Warnings)
		all[id] = &c
	}
	return all
}

// HasUnfinished reports whether an operation that is queued or running names,
// as its element or its requested install name, one that match accepts. A name
// that only the fetched config of an install by URL holds is not known here.
func (g *GalleryService) HasUnfinished(match func(element string) bool) bool {
	g.Lock()
	defer g.Unlock()
	for id, s := range g.statuses {
		if s == nil || s.Processed {
			continue
		}
		if name := g.requested[id]; match(s.GalleryElementName) || name != "" && match(name) {
			return true
		}
	}
	return false
}

// ReapStaleOperations marks abandoned in-progress operations (pending/
// downloading/processing) older than `age` as failed, so an op orphaned by a
// replica that died mid-flight does not linger as "processing" forever. The
// store's CleanStale runs once on startup; this exposes it for periodic
// invocation (a post-startup orphan is otherwise not reaped until the next
// restart). No-op when no gallery store is wired. Returns rows reaped.
func (g *GalleryService) ReapStaleOperations(age time.Duration) (int64, error) {
	g.Lock()
	store := g.galleryStore
	g.Unlock()
	if store == nil {
		return 0, nil
	}
	// Collect the IDs before the update: once CleanStale flips them to
	// "failed" they no longer match the stale predicate.
	staleIDs, err := store.ListStale(age)
	if err != nil {
		xlog.Warn("Failed to list stale gallery operations", "error", err)
	}
	n, err := store.CleanStale(age)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		xlog.Info("Reaped stale gallery operations", "count", n)
	}
	// The database row is only half the picture. GET /models/jobs/<id> and
	// /api/operations read the in-memory statuses map, which is populated
	// locally and via the NATS progress broadcast and never expires. An op
	// orphaned by a replica that died mid-download therefore kept serving its
	// last frozen tick (phase=downloading, processed=false, error=none) on
	// every replica indefinitely, long after the reaper had already given up
	// on the row. Reconcile the in-memory copy with the reap.
	for _, id := range staleIDs {
		g.failStaleStatus(id)
	}
	return n, nil
}

// failStaleStatus flips a locally-cached in-progress status to a terminal
// failure after its store row was reaped. Statuses that already reached a
// terminal state are left alone so a genuine completion or cancellation that
// raced the reaper is not rewritten as a failure.
func (g *GalleryService) failStaleStatus(id string) {
	g.Lock()
	st, ok := g.statuses[id]
	if !ok || st == nil || st.Processed {
		g.Unlock()
		return
	}
	elementName := st.GalleryElementName
	g.Unlock()

	xlog.Warn("Marking orphaned gallery operation as failed", "op_id", id, "element", elementName)
	g.UpdateStatus(id, &OpStatus{
		Processed:          true,
		Error:              errors.New("stale operation reaped (abandoned by a crashed or restarted instance)"),
		Message:            "error: stale operation reaped (abandoned by a crashed or restarted instance)",
		GalleryElementName: elementName,
		Cancellable:        false,
	})
}

// ErrNotCancellable refuses a cancel or a pause of an operation whose status
// says it cannot stop now.
var ErrNotCancellable = errors.New("the operation can no longer be stopped")

// CancelOperation cancels an in-progress operation by its ID.
//
// In distributed mode the UI's cancel click may land on a different replica
// than the one running the operation. We still publish the cancel event in
// that case — the peer holding the cancellation func picks it up via the
// SubjectGalleryCancelWildcard subscriber and runs it locally. The caller
// gets a non-error reply so the UI shows the cancel as accepted.
func (g *GalleryService) CancelOperation(id string) error {
	return g.stopOperation(id, false)
}

// PauseOperation stops a model install and keeps its partial file and its
// request, so ResumeOperation can go on from there. A model upgrade ends as
// cancelled and keeps its partial files for the next one. Any other operation
// would start from zero, so it is refused and keeps running.
func (g *GalleryService) PauseOperation(id string) error {
	return g.stopOperation(id, true)
}

func (g *GalleryService) stopOperation(id string, pause bool) error {
	g.Lock()

	if status, ok := g.statuses[id]; ok && status.Cancelled {
		g.Unlock()
		return fmt.Errorf("operation %q is already cancelled", id)
	}
	// A running operation says when a stop would leave a half-done change:
	// a removal, or a model upgrade once the model is stopped. Refuse it
	// here, before the context is cancelled, instead of hoping the handler
	// ignores the cancel.
	if status, ok := g.statuses[id]; ok && !status.Processed && !status.Cancellable {
		g.Unlock()
		return fmt.Errorf("operation %q cannot be %s now: %w", id, stopWord(pause), ErrNotCancellable)
	}

	if status, ok := g.statuses[id]; pause && ok && !status.Processed && !status.Pausable && !g.keepsPartialUpgrade(id, status) {
		g.Unlock()
		return ErrNotPausable
	}

	actions, localExists := g.cancellations[id]
	if localExists {
		delete(g.cancellations, id)
	}
	request := g.installRequests[id]
	var stopped OpStatus
	if status, ok := g.statuses[id]; ok {
		stopped = *status
	}

	nc := g.natsClient
	store := g.galleryStore

	if !localExists && nc == nil {
		g.Unlock()
		return fmt.Errorf("operation %q not found or already completed", id)
	}

	if status, ok := g.statuses[id]; ok {
		status.Cancelled = true
		status.Processed = true
		status.Message = stopWord(pause)
	} else {
		g.statuses[id] = &OpStatus{
			Cancelled:   true,
			Processed:   true,
			Message:     stopWord(pause),
			Cancellable: false,
		}
	}
	g.Unlock()

	// Persist the terminal status so the cancel survives a restart. Without
	// this the row stays in its active state and re-hydrates straight back into
	// processingBackends on the next replica boot — the UI spins again on an op
	// the admin already cancelled. The peer that broadcasts wins the write; a
	// no-op when standalone (store nil).
	if store != nil {
		if err := store.Cancel(id); err != nil {
			xlog.Warn("Failed to persist gallery operation cancellation", "op_id", id, "error", err)
		}
	}

	if localExists {
		g.recordStop(id, pause, request, stopped)
	}

	// I/O and user-provided callback after Unlock — the cancel-wildcard
	// subscriber loops back into applyCancel on this same replica, which
	// would otherwise deadlock on g.Mutex.
	stopFunc := actions.cancel
	if pause {
		stopFunc = actions.pause
	}
	if stopFunc != nil {
		stopFunc()
	}
	if nc != nil {
		if err := nc.Publish(messaging.SubjectGalleryCancel(id), GalleryCancelEvent{JobID: id, Pause: pause}); err != nil {
			xlog.Warn("Failed to broadcast gallery cancel", "op_id", id, "error", err)
		}
	}

	return nil
}

// keepsPartialUpgrade is true for a model upgrade. A pause ends it, and the
// next upgrade to the same version goes on from the partial files; there is
// nothing to resume. The caller holds the lock.
func (g *GalleryService) keepsPartialUpgrade(id string, status *OpStatus) bool {
	kind := g.changes[id].Kind
	return status.Upgrade && (kind == ChangeModel || kind == "")
}

// recordStop keeps a stopped operation in the change log: a paused install
// waits there to be resumed, anything else is over. The frontend that runs the
// operation writes it.
func (g *GalleryService) recordStop(id string, pause bool, request ManagementOp[gallery.GalleryModel, gallery.ModelConfig], stopped OpStatus) {
	if pause && stopped.Pausable {
		if err := g.pauseChange(id, request, stopped); err != nil {
			xlog.Error("Could not keep a paused install", "op_id", id, "error", err)
		}
		return
	}
	g.finishChange(id, &OpStatus{Processed: true, Cancelled: true})
}

// applyCancel is the broadcast-side counterpart to CancelOperation. The
// wildcard subscriber calls it when a peer publishes a cancel event:
// run the local cancel func if we have one (no echo via NATS), and reflect
// the cancellation in the local statuses map. Idempotent: a replica that
// already cancelled this op locally treats the inbound event as a no-op.
func (g *GalleryService) applyCancel(id string, pause bool) {
	g.Lock()
	if status, ok := g.statuses[id]; ok && !status.Processed && !status.Cancellable {
		// The peer that published the cancel checked an older status; this
		// replica runs the operation and knows it can no longer stop.
		g.Unlock()
		xlog.Warn("Ignoring a cancel of an operation that can no longer be stopped", "op_id", id)
		return
	}
	actions, hasCancel := g.cancellations[id]
	if hasCancel {
		delete(g.cancellations, id)
	}
	request := g.installRequests[id]
	var stopped OpStatus
	if status, ok := g.statuses[id]; ok {
		stopped = *status
	}
	if status, ok := g.statuses[id]; ok {
		if status.Cancelled {
			g.Unlock()
			return
		}
		status.Cancelled = true
		status.Processed = true
		status.Message = stopWord(pause)
	} else {
		g.statuses[id] = &OpStatus{
			Cancelled:   true,
			Processed:   true,
			Message:     stopWord(pause),
			Cancellable: false,
		}
	}
	g.Unlock()

	if hasCancel {
		g.recordStop(id, pause, request, stopped)
	}

	// Invoke the cancel func after Unlock so a callback that touches
	// GalleryService doesn't re-enter the mutex.
	stopFunc := actions.cancel
	if pause {
		stopFunc = actions.pause
	}
	if hasCancel && stopFunc != nil {
		stopFunc()
	}
}

// NewUserCancellableContext returns a child context whose CancelFunc cancels
// with the downloader.ErrUserCancelled cause. This lets the download layer
// distinguish a deliberate user cancel (discard the half-downloaded .partial)
// from an incidental cancellation such as process shutdown (keep the .partial
// so the next run resumes via Range instead of restarting from zero).
// NewUserCancellableContext creates distinct callbacks for destructive cancel
// and resume-safe pause while sharing one operation context.
func NewUserCancellableContext(parent context.Context) (context.Context, context.CancelFunc, context.CancelFunc) {
	ctx, cancelCause := context.WithCancelCause(parent)
	return ctx,
		func() { cancelCause(downloader.ErrUserCancelled) },
		func() { cancelCause(context.Canceled) }
}

type cancellationActions struct {
	cancel context.CancelFunc
	pause  context.CancelFunc
}

func (g *GalleryService) storeCancellation(id string, cancelFunc, pauseFunc context.CancelFunc) {
	g.Lock()
	defer g.Unlock()
	if pauseFunc == nil {
		pauseFunc = cancelFunc
	}
	g.cancellations[id] = cancellationActions{cancel: cancelFunc, pause: pauseFunc}
}

// StoreCancellation is a public method to store a cancellation function for an operation
// This allows cancellation functions to be stored immediately when operations are created,
// enabling cancellation of queued operations that haven't started processing yet.
func (g *GalleryService) StoreCancellation(id string, cancelFunc context.CancelFunc) {
	g.storeCancellation(id, cancelFunc, cancelFunc)
}

// StoreCancellationActions registers distinct destructive-cancel and
// resume-safe pause callbacks for an operation.
func (g *GalleryService) StoreCancellationActions(id string, cancelFunc, pauseFunc context.CancelFunc) {
	g.storeCancellation(id, cancelFunc, pauseFunc)
}

// RemoveCancellation drops the cancellation of an operation that ended. A job
// that registered its own cancel with StoreCancellation calls it when it ends.
func (g *GalleryService) RemoveCancellation(id string) { g.removeCancellation(id) }

// removeCancellation removes a cancellation function when operation completes
func (g *GalleryService) removeCancellation(id string) {
	g.Lock()
	defer g.Unlock()
	delete(g.cancellations, id)
}

// runOpHandler runs one operation handler and converts a panic into an error.
//
// The gallery worker is a single goroutine consuming both channels serially. A
// panic anywhere in an install handler (a malformed gallery entry, a nil
// dereference in a backend-specific path) took down the entire process with it,
// and every queued operation went with it. Containing the panic to the
// operation that caused it keeps the consumer alive so subsequent operations
// are still picked up, and surfaces the failure on the op itself instead of as
// an unexplained restart.
func runOpHandler(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			xlog.Error("Gallery operation handler panicked", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("gallery operation handler panicked: %v", r)
		}
	}()
	return fn()
}

func (g *GalleryService) Start(c context.Context, cl *config.ModelConfigLoader, systemState *system.SystemState) error {
	g.Lock()
	g.configLoader, g.systemState = cl, systemState
	g.Unlock()
	// updates the status with an error
	var updateError func(id string, e error)
	if !g.appConfig.OpaqueErrors {
		updateError = func(id string, e error) {
			xlog.Error("Gallery operation failed", "op_id", id, "error", e)
			g.UpdateStatus(id, &OpStatus{Error: e, StorageLimit: reclaim.LimitFailureOf(e), ErrorKey: string(gallery.UpgradeCodeOf(e)), RolledBack: gallery.UpgradeRolledBack(e), Processed: true, Message: "error: " + e.Error()})
		}
	} else {
		updateError = func(id string, e error) {
			xlog.Error("Gallery operation failed", "op_id", id, "error", e)
			g.UpdateStatus(id, &OpStatus{Error: fmt.Errorf("an error occurred"), ErrorKey: string(gallery.UpgradeCodeOf(e)), RolledBack: gallery.UpgradeRolledBack(e), Processed: true})
		}
	}

	// Backend and model operations have their own loops. A slow backend
	// operation no longer holds back model operations, and the other way round.
	sched := newOpScheduler(func() int { return g.maxConcurrentBackendOps() })
	g.backendScheduler = sched

	go func() {
		ticker := time.NewTicker(schedulerPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-c.Done():
				// Operations that never started are failed, not left as
				// "queued" forever. Running ones follow their own contexts.
				sched.abandonAll()
				return
			case <-ticker.C:
				// Picks up a raised limit while operations wait.
				if sched.hasPending() {
					sched.kick()
				}
			case op := <-g.BackendGalleryChannel:
				// Create context if not provided
				if op.Context == nil {
					op.Context, op.CancelFunc, op.PauseFunc = NewUserCancellableContext(c)
					g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
				} else if op.CancelFunc != nil {
					g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
				}
				sched.submit(&opTask{
					key: backendOpKey(op.GalleryElementName, op.ExternalName),
					ctx: op.Context,
					run: func() { g.runBackendOp(&op, systemState, updateError) },
					abandon: func() {
						g.abandonQueued(op.ID, op.GalleryElementName)
						g.removeCancellation(op.ID)
					},
				})
			}
		}
	}()

	// Model operations (install, delete, upgrade) go through their own
	// scheduler, like backend operations. A single serial loop made an
	// upgrade wait for every upgrade before it. Operations on the same model
	// still run one at a time.
	modelSched := newOpScheduler(func() int { return g.maxConcurrentModelOps() })
	g.modelScheduler = modelSched

	go func() {
		ticker := time.NewTicker(schedulerPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-c.Done():
				modelSched.abandonAll()
				return
			case <-ticker.C:
				if modelSched.hasPending() {
					modelSched.kick()
				}
			case op := <-g.ModelGalleryChannel:
				// Create context if not provided
				if op.Context == nil {
					op.Context, op.CancelFunc, op.PauseFunc = NewUserCancellableContext(c)
					g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
				} else if op.CancelFunc != nil {
					g.storeCancellation(op.ID, op.CancelFunc, op.PauseFunc)
				}
				modelSched.submit(&opTask{
					key: backendOpKey(op.GalleryElementName, ""),
					ctx: op.Context,
					run: func() { g.runModelOp(&op, cl, systemState, updateError) },
					abandon: func() {
						g.abandonQueued(op.ID, op.GalleryElementName)
						g.removeCancellation(op.ID)
					},
				})
			}
		}
	}()

	return nil
}

// maxConcurrentModelOps is the number of model operations allowed to run at
// once. It follows the runtime setting.
func (g *GalleryService) maxConcurrentModelOps() int {
	if g.appConfig == nil {
		return 1
	}
	return g.appConfig.ModelOperationLimit()
}

// runModelOp runs one model operation once the scheduler gives it a slot.
func (g *GalleryService) runModelOp(op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig], cl *config.ModelConfigLoader, systemState *system.SystemState, updateError func(string, error)) {
	// Create DB record for distributed tracking
	if g.galleryStore != nil {
		opType := "model_install"
		switch {
		case op.Delete:
			opType = "model_delete"
		case op.Rollback:
			opType = "model_rollback"
		case op.Upgrade:
			opType = "model_upgrade"
		}
		if err := g.galleryStore.Create(&distributed.GalleryOperationRecord{
			ID:                 op.ID,
			GalleryElementName: op.GalleryElementName,
			OpType:             opType,
			Status:             "pending",
			// Create runs at dequeue, so this is the running-phase
			// value: a running delete is not cancellable, an install
			// is. The queued phase before this point is cancellable
			// either way (see markQueued).
			Cancellable: !op.Delete,
		}); err != nil {
			xlog.Warn("Failed to create gallery operation record", "op_id", op.ID, "error", err)
		}
	}
	g.noteVersionBefore(op.ID)
	err := runOpHandler(func() error { return g.modelHandler(op, cl, systemState) })
	if err != nil {
		updateError(op.ID, err)
	}
	g.announceOp(op.ID, op.GalleryElementName, false, op.Delete, op.Upgrade, op.InRun, err)
	g.removeCancellation(op.ID)
}

// maxConcurrentBackendOps is the number of backend operations allowed to run
// at once. It follows the runtime setting.
func (g *GalleryService) maxConcurrentBackendOps() int {
	if g.appConfig == nil {
		return 1
	}
	return g.appConfig.BackendOperationLimit()
}

// runBackendOp runs one backend operation once the scheduler gives it a slot.
func (g *GalleryService) runBackendOp(op *ManagementOp[gallery.GalleryBackend, any], systemState *system.SystemState, updateError func(string, error)) {
	// Create DB record for distributed tracking
	if g.galleryStore != nil {
		opType := "backend_install"
		switch {
		case op.Delete:
			opType = "backend_delete"
		case op.Rollback:
			opType = "backend_rollback"
		case op.Upgrade:
			opType = "backend_upgrade"
		}
		if err := g.galleryStore.Create(&distributed.GalleryOperationRecord{
			ID:                 op.ID,
			GalleryElementName: op.GalleryElementName,
			OpType:             opType,
			Status:             "pending",
			// Create runs at dequeue, so this is the running-phase
			// value: a running delete is not cancellable, an install
			// is, matching the model channel. The queued phase before
			// this point is cancellable either way (see markQueued).
			Cancellable: !op.Delete,
		}); err != nil {
			// Not fatal: the install still runs and the in-memory
			// status still updates. Logged because without the row
			// the cross-replica dedup guard and hydration cannot
			// see this operation at all.
			xlog.Warn("Failed to create gallery operation record", "op_id", op.ID, "error", err)
		}
	}
	g.noteVersionBefore(op.ID)
	err := runOpHandler(func() error { return g.backendHandler(op, systemState) })
	if err != nil && op.Upgrade {
		// A panic leaves the handler without its own code.
		err = gallery.WithUpgradeCode(gallery.UpgradeFailureUnknown, err)
	}
	if err != nil {
		updateError(op.ID, err)
	} else if g.OnBackendOpCompleted != nil {
		// Let listeners (e.g. UpgradeChecker) refresh their view of
		// installed state. Run off the worker goroutine so a slow
		// callback doesn't stall the next queued operation.
		go g.OnBackendOpCompleted()
	}
	// The backend handler renames the element when the install derived a name.
	g.announceOp(op.ID, op.GalleryElementName, true, op.Delete, op.Upgrade, op.InRun, err)
	g.removeCancellation(op.ID)
}

// SubscribeBroadcasts opens the wildcard subscriptions that keep this
// replica's in-memory statuses + cancellation state in sync with peers.
// Returns an error if the progress subscription fails; cancel-sub failures
// are not fatal but are logged.
//
// Hydrate should be called before this so the freshly-started replica has
// the pre-existing operations before live updates start flowing.
func (g *GalleryService) SubscribeBroadcasts() error {
	g.Lock()
	nc := g.natsClient
	g.Unlock()
	if nc == nil {
		return nil
	}

	progressSub, err := messaging.SubscribeJSON(nc, messaging.SubjectGalleryProgressWildcard, func(evt GalleryProgressEvent) {
		if evt.JobID == "" || evt.Status == nil {
			return
		}
		g.mergeStatus(evt.JobID, evt.Status)
	})
	if err != nil {
		return fmt.Errorf("subscribing to gallery progress wildcard: %w", err)
	}

	cancelSub, err := messaging.SubscribeJSON(nc, messaging.SubjectGalleryCancelWildcard, func(evt GalleryCancelEvent) {
		if evt.JobID == "" {
			return
		}
		g.applyCancel(evt.JobID, evt.Pause)
	})
	if err != nil {
		if uerr := progressSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial gallery progress sub", "error", uerr)
		}
		return fmt.Errorf("subscribing to gallery cancel wildcard: %w", err)
	}

	modelsSub, err := messaging.SubscribeJSON(nc, messaging.SubjectCacheInvalidateModels, func(evt messaging.CacheInvalidateEvent) {
		g.Lock()
		cb := g.OnModelsChanged
		g.Unlock()
		if cb != nil {
			cb(evt)
		}
	})
	if err != nil {
		if uerr := progressSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial gallery progress sub", "error", uerr)
		}
		if uerr := cancelSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial gallery cancel sub", "error", uerr)
		}
		return fmt.Errorf("subscribing to models invalidation: %w", err)
	}

	backendsSub, err := messaging.SubscribeJSON(nc, messaging.SubjectCacheInvalidateBackends, func(_ messaging.CacheInvalidateEvent) {
		g.Lock()
		cb := g.OnBackendOpCompleted
		g.Unlock()
		if cb != nil {
			// Run off-goroutine so a slow UpgradeChecker doesn't stall the
			// NATS receive loop. Matches the local fire-after-install path.
			go cb()
		}
	})
	if err != nil {
		if uerr := progressSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial gallery progress sub", "error", uerr)
		}
		if uerr := cancelSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial gallery cancel sub", "error", uerr)
		}
		if uerr := modelsSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial models sub", "error", uerr)
		}
		return fmt.Errorf("subscribing to backends invalidation: %w", err)
	}

	g.Lock()
	g.broadcastSubs = append(g.broadcastSubs, progressSub, cancelSub, modelsSub, backendsSub)
	g.Unlock()
	return nil
}

// CloseBroadcasts drops the wildcard subscriptions. Safe to call multiple times.
func (g *GalleryService) CloseBroadcasts() {
	g.Lock()
	subs := g.broadcastSubs
	g.broadcastSubs = nil
	g.Unlock()
	for _, s := range subs {
		if err := s.Unsubscribe(); err != nil {
			xlog.Warn("GalleryService unsubscribe failed", "error", err)
		}
	}
}

// Hydrate loads still-active operations from the GalleryStore into the
// in-memory statuses map so a freshly-started replica does not return an
// empty /api/operations payload while a peer is mid-install. Idempotent.
// No-op when no store is wired.
//
// The reconstructed OpStatus carries no Error type — the DB stores the
// message as a string and Hydrate surfaces it via errors.New so the UI's
// "operation failed" banner survives a frontend restart.
func (g *GalleryService) Hydrate() error {
	g.Lock()
	store := g.galleryStore
	g.Unlock()
	if store == nil {
		return nil
	}
	ops, err := store.ListActive()
	if err != nil {
		return fmt.Errorf("listing active gallery ops: %w", err)
	}
	g.Lock()
	defer g.Unlock()
	for _, op := range ops {
		// Skip rows that already have an in-memory status — the live
		// broadcast subscriber will fill any gaps with fresher data.
		if _, ok := g.statuses[op.ID]; ok {
			continue
		}
		st := &OpStatus{
			Message:            op.Message,
			Progress:           op.Progress,
			Phase:              op.Phase,
			CurrentBytes:       op.CurrentBytes,
			TotalBytes:         op.TotalBytes,
			FileName:           op.FileName,
			TotalFileSize:      op.TotalFileSize,
			DownloadedFileSize: op.DownloadedFileSize,
			GalleryElementName: op.GalleryElementName,
			Cancellable:        op.Cancellable,
			Deletion:           IsDeleteOpType(op.OpType),
		}
		if op.Error != "" {
			st.Error = errors.New(op.Error)
		}
		st.ErrorKey = op.ErrorKey
		st.RolledBack = op.RolledBack
		st.Unconfirmed = op.Unconfirmed
		g.statuses[op.ID] = st
	}
	xlog.Info("Hydrated gallery service statuses from store", "count", len(ops))
	return nil
}

// ModelUpgrader runs the upgrade of an installed model (modelupdates). It
// reports each phase through progress and returns when the upgrade is
// confirmed, rolled back or failed.
type ModelUpgrader interface {
	UpgradeModel(ctx context.Context, opID, name string, opts ModelUpgradeOptions, progress func(*OpStatus)) error
}

// SetModelLock sets the cluster-wide lock of one model that an install takes
// around its commit, so it neither runs into an upgrade on another frontend
// nor replaces its journal.
func (g *GalleryService) SetModelLock(lock gallery.ModelLock) {
	g.Lock()
	defer g.Unlock()
	g.modelLock = lock
}

// SetSpaceReserver sets what makes room on the disk before a model install
// downloads its files. The storage reclaim is wired here.
func (g *GalleryService) SetSpaceReserver(r gallery.SpaceReserver) {
	g.Lock()
	defer g.Unlock()
	g.spaceReserver = r
}

// SetSpaceReserverGate sets the check that tells whether the space reserver
// is on. While it returns false, an install does not size its files.
func (g *GalleryService) SetSpaceReserverGate(on gallery.SpaceReserverGate) {
	g.Lock()
	defer g.Unlock()
	g.spaceReserverGate = on
}

func (g *GalleryService) getSpaceReserverGate() gallery.SpaceReserverGate {
	g.Lock()
	defer g.Unlock()
	return g.spaceReserverGate
}

func (g *GalleryService) getSpaceReserver() gallery.SpaceReserver {
	g.Lock()
	defer g.Unlock()
	return g.spaceReserver
}

func (g *GalleryService) getModelLock() gallery.ModelLock {
	g.Lock()
	defer g.Unlock()
	return g.modelLock
}

// SetModelUpgrader sets what runs model upgrade operations. Without one a
// model upgrade operation fails.
func (g *GalleryService) SetModelUpgrader(u ModelUpgrader) {
	g.Lock()
	defer g.Unlock()
	g.modelUpgrader = u
}

func (g *GalleryService) getModelUpgrader() ModelUpgrader {
	g.Lock()
	defer g.Unlock()
	return g.modelUpgrader
}

// SetOnOpFinished sets the OnOpFinished hook. It is safe while operations run.
func (g *GalleryService) SetOnOpFinished(f func(OpResult)) {
	g.Lock()
	defer g.Unlock()
	g.OnOpFinished = f
}

// OpOutcome is how an operation ended.
type OpOutcome string

const (
	OpCompleted OpOutcome = "completed"
	OpFailed    OpOutcome = "failed"
	OpCancelled OpOutcome = "cancelled"
)

// OpResult is what OnOpFinished reports.
type OpResult struct {
	ID       string
	Name     string
	Backend  bool // a backend operation; false for a model
	Deletion bool
	Upgrade  bool
	// Rollback went back to the previous version; Upgrade is true too.
	Rollback bool
	// Addon is an add-on install or upgrade; Backend is false then.
	Addon bool
	// Plugin is a plugin install or update; By is the user who started it.
	Plugin bool
	By     string
	// NeedsApproval is a failed add-on install that waits for the
	// administrator to review its host access again.
	NeedsApproval bool
	// InRun is an operation an upgrade run started; the run reports it.
	InRun   bool
	Outcome OpOutcome
	// Err is the reason of a failure, as the operation reports it.
	Err string
}

// announceOp reports the end of an operation to OnOpFinished. The final status
// decides: a cancelled operation is cancelled whatever error it returned, one
// that wrote "completed" is completed (a model removed with files left over
// returns an error after that), and an error otherwise is a failure. An
// operation that ended in none of these (another frontend already runs the
// same element) says nothing.
func (g *GalleryService) announceOp(id, name string, backend, deletion, upgrade, inRun bool, err error) {
	if id == "" {
		return
	}
	g.Lock()
	cb := g.OnOpFinished
	st := g.statuses[id]
	var cancelled, completed bool
	var statusErr error
	if st != nil {
		cancelled, completed, statusErr = st.Cancelled, st.Processed && st.Message == MessageCompleted && st.Error == nil, st.Error
	}
	g.Unlock()
	if cb == nil {
		return
	}
	res := OpResult{ID: id, Name: name, Backend: backend, Deletion: deletion, Upgrade: upgrade, InRun: inRun}
	if st != nil {
		res.Rollback = st.Rollback
	}
	switch {
	case cancelled:
		res.Outcome = OpCancelled
	case completed:
		res.Outcome = OpCompleted
	case err != nil || statusErr != nil:
		res.Outcome = OpFailed
		if statusErr != nil {
			res.Err = statusErr.Error()
		} else {
			res.Err = err.Error()
		}
	default:
		return
	}
	go cb(res)
}

// stopWord is how an operation that ended on a stop reads: paused or cancelled.
func stopWord(pause bool) string {
	if pause {
		return "paused"
	}
	return "cancelled"
}

// DeleteModelNow deletes an installed model in the calling goroutine and
// returns when it is gone, with the same steps as a queued delete: unload,
// remove the files, refresh the configuration loader, tell the other
// frontends and forget the usage record. The operation is recorded, so it
// shows in the list of operations and in the notifications.
//
// It does not go through the queue because a caller that runs inside an
// operation, such as the storage reclaim before an install, would otherwise
// wait for a queue slot that its own operation holds.
//
// A *gallery.IncompleteDeleteError means the model is gone but some files
// could not be removed.
//
// ctx carries who asked (WithOrigin). Without it the server freed the space by
// itself.
func (g *GalleryService) DeleteModelNow(ctx context.Context, name string) error {
	g.Lock()
	cl, systemState := g.configLoader, g.systemState
	g.Unlock()
	if cl == nil || systemState == nil {
		return fmt.Errorf("the gallery service is not started, cannot delete model %q", name)
	}
	op := &ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		ID:                 uuid.NewString(),
		GalleryElementName: name,
		Delete:             true,
		Origin:             OriginFrom(ctx, Origin{Source: SourceAuto}),
	}
	g.StartChange(changeOf(op, ChangeModel))
	g.noteVersionBefore(op.ID)
	g.markQueued(op.ID, name, OpStatus{Deletion: true})
	err := runOpHandler(func() error { return g.modelHandler(op, cl, systemState) })
	if err != nil {
		g.UpdateStatus(op.ID, &OpStatus{Error: err, Processed: true, Message: "error: " + err.Error(), GalleryElementName: name})
	}
	g.announceOp(op.ID, name, false, true, false, false, err)
	return err
}
