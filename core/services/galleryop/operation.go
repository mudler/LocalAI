package galleryop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/pkg/xsync"
	"github.com/mudler/xlog"
)

type ManagementOp[T any, E any] struct {
	ID                 string
	GalleryElementName string
	Delete             bool

	Req T

	// If specified, we install directly the gallery element
	GalleryElement *E

	Galleries        []config.Gallery
	BackendGalleries []config.Gallery

	// Context for cancellation support
	Context    context.Context
	CancelFunc context.CancelFunc
	PauseFunc  context.CancelFunc

	// External backend installation parameters (for OCI/URL/path)
	// These are used when installing backends from external sources rather than galleries
	ExternalURI   string // The OCI image, URL, or path
	ExternalName  string // Custom name for the backend
	ExternalAlias string // Custom alias for the backend

	// TargetNodeID scopes a backend install/upgrade to a single worker node.
	// Empty means fan out to every healthy backend node (the previous behavior).
	// Set by InstallBackendOnNodeEndpoint so an admin can install a hardware-specific
	// build on one node without touching the rest of the cluster.
	TargetNodeID string

	// BackendAvailability is the execution target's view of installed
	// backends, set by the gallery service when it dispatches a model op so
	// the install layer does not have to know whether inference is local or
	// on workers.
	BackendAvailability gallery.BackendAvailability
	// SpaceReserver makes room on the disk before an install downloads. The
	// service fills it in when the caller leaves it empty.
	SpaceReserver gallery.SpaceReserver
	// SpaceReserverGate tells whether SpaceReserver wants to run. The service
	// fills it in together with SpaceReserver.
	SpaceReserverGate gallery.SpaceReserverGate

	// ModelLock is the cluster-wide lock of the model, taken around the commit
	// of an install; set by the gallery service when it dispatches a model op.
	// Nil takes none.
	ModelLock gallery.ModelLock

	// Variant pins a model install to one of the gallery entry's declared
	// variants, by that variant's model name. Empty means auto-select: LocalAI
	// picks the largest variant this host's backend support and memory can
	// actually run, and falls back to the entry's own build.
	//
	// A name that is not among the entry's variants fails the install rather
	// than quietly auto-selecting, so a typo cannot masquerade as a choice.
	Variant string

	// Upgrade is true if this is an upgrade operation (not a fresh install).
	// For a model, GalleryElementName is the installed model name and
	// ModelUpgrade holds the options; the gallery service hands the op to
	// its ModelUpgrader.
	Upgrade bool
	// Rollback goes back to the previous version that is kept. Upgrade is set
	// too: a roll back fails, and is never cleaned up after, like an upgrade.
	Rollback bool
	// RollbackTo is the version a roll back goes back to, for the history.
	RollbackTo string

	// InRun is true for an operation that an upgrade run started. The run
	// writes its own rows in the inbox, so OnOpFinished reports the end of
	// such an operation with OpResult.InRun set.
	InRun bool

	// Origin says who asked for the operation, for the change log.
	Origin Origin
	// resumed marks a paused install that goes on: the change log has it.
	resumed bool
	// ModelUpgrade are the options of a model upgrade. Nil means the
	// defaults.
	ModelUpgrade *ModelUpgradeOptions

	// Force reinstalls a backend even when it is already installed and
	// runnable. Without it a backend install op is idempotent — API clients
	// that ensure a backend exists on every boot must not trigger a full
	// artifact re-download each time. The UI's explicit "Reinstall backend"
	// action sets it.
	Force bool
}

// ModelUpgradeOptions are the options of a model upgrade operation.
type ModelUpgradeOptions struct {
	// ConfigOnly applies the model config and the prompt templates only.
	ConfigOnly bool `json:"config_only,omitempty"`
	// Choices are mine or gallery for each edited key the update changes.
	Choices map[string]string `json:"choices,omitempty"`
	// Retry runs a failed upgrade again.
	Retry bool `json:"retry,omitempty"`
	// EndHold upgrades a held model and ends its hold.
	EndHold bool `json:"end_hold,omitempty"`
	// Rollback goes back to the previous version that is kept.
	Rollback bool `json:"-"`
	// InRun marks the upgrade as one of an upgrade run (ManagementOp.InRun).
	InRun bool `json:"-"`
	// Origin says who asked (ManagementOp.Origin).
	Origin Origin `json:"-"`
}

// MessageCompleted is the Message of the final status of an operation that
// succeeded. The completion checks (the end-of-operation report, the eviction
// of finished operations) compare with it, so every writer must use it.
const MessageCompleted = "completed"

// messageOtherInstance starts the message of an operation that did nothing
// because another frontend already works on the same element.
const messageOtherInstance = "already being processed by another instance"

type OpStatus struct {
	Deletion bool `json:"deletion"` // Deletion is true if the operation is a deletion
	// Upgrade is true if the operation re-installs a backend to move it to a
	// newer build. Without it an upgrade reads as an install: the UI needs the
	// difference for its wording and for what Retry has to call.
	Upgrade bool `json:"upgrade,omitempty"`
	// Rollback is true if the operation goes back to the previous version.
	Rollback bool   `json:"rollback,omitempty"`
	FileName string `json:"file_name"`
	// FileIndex and FileCount place the file being downloaded in the files of
	// the operation: file FileIndex (from 1) of FileCount. FileCount is 0 when
	// the operation does not know its files ahead (a gallery install resolves
	// them as it runs); FileIndex is then the order the files started in.
	FileIndex int   `json:"file_index,omitempty"`
	FileCount int   `json:"file_count,omitempty"`
	Error     error `json:"-"` // see MarshalJSON: serialized to "error" as a string
	// ErrorKey is the stable code of a failed backend upgrade (the string
	// of a gallery.UpgradeFailureCode), next to the text of the failure. It
	// is empty for every other outcome. Readers branch on it, never on the
	// message.
	ErrorKey string `json:"error_key,omitempty"`
	// StorageLimit is set when the operation failed because storage reclaim
	// cannot make room for its download within the limits.
	StorageLimit *reclaim.LimitFailure `json:"storage_limit,omitempty"`
	// RolledBack is true for a failed backend upgrade (or forced install)
	// whose new build did not start and whose previous build was put back:
	// the backend still runs the version it ran before. On a cluster it is
	// true when every node that failed rolled back.
	RolledBack bool `json:"rolled_back,omitempty"`
	// Unconfirmed is true for a backend upgrade whose outcome is not known:
	// a worker did not reply (a timeout, or a link that broke after it took
	// the request). It is neither a failure nor a success; a later check of
	// the node decides.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// Warnings are notes the operation raised without failing: today, what the
	// GGUF malware scan found in a downloaded file. They stay on the status
	// (and on the history record) so the UI can show them next to the outcome.
	Warnings           []string `json:"warnings,omitempty"`
	Processed          bool     `json:"processed"`
	Message            string   `json:"message"`
	Progress           float64  `json:"progress"`
	Phase              string   `json:"phase,omitempty"`
	CurrentBytes       int64    `json:"current_bytes,omitempty"`
	TotalBytes         int64    `json:"total_bytes,omitempty"`
	TotalFileSize      string   `json:"file_size"`
	DownloadedFileSize string   `json:"downloaded_size"`
	GalleryElementName string   `json:"gallery_element_name"`
	Cancelled          bool     `json:"cancelled"`   // Cancelled is true if the operation was cancelled
	Cancellable        bool     `json:"cancellable"` // Cancellable is true if the operation can be cancelled
	// Pausable is true for an install that a pause would keep and a resume
	// continue. Admission sets it and it holds while the operation can be
	// cancelled.
	Pausable bool `json:"pausable,omitempty"`

	// Nodes is the per-node breakdown for a fanned-out backend install.
	// Populated by DistributedBackendManager (per-node terminal status)
	// and by the Phase 2 progress bridge (per-byte ticks). The
	// /api/operations handler surfaces this so the UI can render an
	// expandable per-node view of an in-flight install.
	Nodes []NodeProgress `json:"nodes,omitempty"`
}

// opStatusWire is the JSON shape used when an OpStatus crosses a process
// boundary (NATS broadcast). The Error field on OpStatus is an `error`
// interface, which json.Marshal flattens to `{}` because the concrete error
// type usually has no exported fields — so a failed install replicated to a
// peer frontend would arrive with a nil error and the UI would never surface
// the failure. opStatusWire serializes the error as its Error() string and
// reconstructs it on read.
type opStatusWire struct {
	Deletion           bool                  `json:"deletion"`
	Upgrade            bool                  `json:"upgrade,omitempty"`
	Rollback           bool                  `json:"rollback,omitempty"`
	FileName           string                `json:"file_name"`
	FileIndex          int                   `json:"file_index,omitempty"`
	FileCount          int                   `json:"file_count,omitempty"`
	ErrorMessage       string                `json:"error,omitempty"`
	ErrorKey           string                `json:"error_key,omitempty"`
	StorageLimit       *reclaim.LimitFailure `json:"storage_limit,omitempty"`
	RolledBack         bool                  `json:"rolled_back,omitempty"`
	Unconfirmed        bool                  `json:"unconfirmed,omitempty"`
	Warnings           []string              `json:"warnings,omitempty"`
	Processed          bool                  `json:"processed"`
	Message            string                `json:"message"`
	Progress           float64               `json:"progress"`
	Phase              string                `json:"phase,omitempty"`
	CurrentBytes       int64                 `json:"current_bytes,omitempty"`
	TotalBytes         int64                 `json:"total_bytes,omitempty"`
	TotalFileSize      string                `json:"file_size"`
	DownloadedFileSize string                `json:"downloaded_size"`
	GalleryElementName string                `json:"gallery_element_name"`
	Cancelled          bool                  `json:"cancelled"`
	Cancellable        bool                  `json:"cancellable"`
	Pausable           bool                  `json:"pausable,omitempty"`
	Nodes              []NodeProgress        `json:"nodes,omitempty"`
}

func (o OpStatus) MarshalJSON() ([]byte, error) {
	w := opStatusWire{
		Deletion:           o.Deletion,
		Upgrade:            o.Upgrade,
		Rollback:           o.Rollback,
		FileName:           o.FileName,
		FileIndex:          o.FileIndex,
		FileCount:          o.FileCount,
		Processed:          o.Processed,
		Message:            o.Message,
		Progress:           o.Progress,
		Phase:              o.Phase,
		CurrentBytes:       o.CurrentBytes,
		TotalBytes:         o.TotalBytes,
		TotalFileSize:      o.TotalFileSize,
		DownloadedFileSize: o.DownloadedFileSize,
		GalleryElementName: o.GalleryElementName,
		Cancelled:          o.Cancelled,
		Cancellable:        o.Cancellable,
		Pausable:           o.Pausable,
		Nodes:              o.Nodes,
	}
	w.ErrorKey = o.ErrorKey
	w.StorageLimit = o.StorageLimit
	w.RolledBack = o.RolledBack
	w.Unconfirmed = o.Unconfirmed
	w.Warnings = o.Warnings
	if o.Error != nil {
		w.ErrorMessage = o.Error.Error()
	}
	return json.Marshal(w)
}

func (o *OpStatus) UnmarshalJSON(data []byte) error {
	var w opStatusWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	o.Deletion = w.Deletion
	o.Upgrade = w.Upgrade
	o.Rollback = w.Rollback
	o.FileName = w.FileName
	o.FileIndex = w.FileIndex
	o.FileCount = w.FileCount
	o.Processed = w.Processed
	o.Message = w.Message
	o.Progress = w.Progress
	o.Phase = w.Phase
	o.CurrentBytes = w.CurrentBytes
	o.TotalBytes = w.TotalBytes
	o.TotalFileSize = w.TotalFileSize
	o.DownloadedFileSize = w.DownloadedFileSize
	o.GalleryElementName = w.GalleryElementName
	o.Cancelled = w.Cancelled
	o.Cancellable = w.Cancellable
	o.Pausable = w.Pausable
	o.Nodes = w.Nodes
	o.ErrorKey = w.ErrorKey
	o.StorageLimit = w.StorageLimit
	o.RolledBack = w.RolledBack
	o.Unconfirmed = w.Unconfirmed
	o.Warnings = w.Warnings
	if w.ErrorMessage != "" {
		o.Error = errors.New(w.ErrorMessage)
	} else {
		o.Error = nil
	}
	return nil
}

// OpCacheEvent is the NATS payload broadcast by frontend replicas when an
// admin operation is admitted (SubjectGalleryOpStart) or dismissed
// (SubjectGalleryOpEnd). Peers merge these into their local OpCache so a
// load-balanced /api/operations poll never returns an empty list while a
// peer is mid-install.
type OpCacheEvent struct {
	JobID     string `json:"job_id"`
	CacheKey  string `json:"cache_key"`
	IsBackend bool   `json:"is_backend"`
}

// GalleryProgressEvent is the NATS payload for an OpStatus broadcast. It
// wraps OpStatus with the opID/JobID so subscribers reading the wildcard
// subject don't need to parse it back out of the NATS subject string.
type GalleryProgressEvent struct {
	JobID  string    `json:"job_id"`
	Status *OpStatus `json:"status"`
}

// GalleryCancelEvent is the NATS payload for a gallery cancellation. The
// local cancellation func may live on a different frontend replica than the
// one that received the UI cancel button click; the broadcast subscriber
// runs the cancel func on whichever replica registered it.
type GalleryCancelEvent struct {
	JobID string `json:"id"`
	Pause bool   `json:"pause,omitempty"`
}

// NodeStatus values shared between NodeProgress (per-node tick) and the
// NodeOpStatus surfaced by DistributedBackendManager's fan-out. Defined
// as exported constants so producers (the manager, the progress bridge)
// and consumers (the /api/operations handler, the React OperationsBar
// through its JSON contract) stay in sync via a single source of truth.
const (
	NodeStatusQueued          = "queued"            // node accepted the intent but install has not started
	NodeStatusDownloading     = "downloading"       // worker is actively pulling the OCI image
	NodeStatusRunningOnWorker = "running_on_worker" // NATS round-trip timed out but worker is still installing
	NodeStatusSuccess         = "success"           // install completed on this node
	NodeStatusError           = "error"             // install failed on this node
	// The two below are used by backend upgrades only.
	NodeStatusRolledBack  = "rolled_back" // the new build did not start; the previous build is back
	NodeStatusUnconfirmed = "unconfirmed" // the reply never arrived; the outcome is not known
)

// NodeProgress is a single node's contribution to a backend install
// operation. Populated by DistributedBackendManager (per-node terminal
// status) and by the Phase 2 progress bridge (per-byte ticks). Read by
// the /api/operations handler so the UI can render an expandable
// per-node breakdown.
//
// Status holds one of the NodeStatus* constants above.
type NodeProgress struct {
	NodeID     string  `json:"node_id"`
	NodeName   string  `json:"node_name"`
	Status     string  `json:"status"`
	FileName   string  `json:"file_name,omitempty"`
	Current    string  `json:"current,omitempty"`
	Total      string  `json:"total,omitempty"`
	Percentage float64 `json:"percentage"`
	Phase      string  `json:"phase,omitempty"`
	Error      string  `json:"error,omitempty"`
	// ErrorKey is the gallery.UpgradeFailureCode of a failed backend upgrade
	// on this node (status error or rolled_back).
	ErrorKey string `json:"error_key,omitempty"`
}

type OpCache struct {
	status         *xsync.SyncedMap[string, string]
	backendOps     *xsync.SyncedMap[string, bool] // Tracks which operations are backend operations
	galleryService *GalleryService

	// Finished operations, for GET /api/operations/history. started stamps the
	// start time when an op enters the cache so the record can report duration.
	history *opHistory
	started *xsync.SyncedMap[string, time.Time]

	// Distributed sync (nil when standalone).
	mu    sync.RWMutex
	nats  messaging.Broadcaster
	store *distributed.GalleryStore
	subs  []messaging.Subscription
}

func NewOpCache(galleryService *GalleryService) *OpCache {
	return &OpCache{
		status:         xsync.NewSyncedMap[string, string](),
		backendOps:     xsync.NewSyncedMap[string, bool](),
		galleryService: galleryService,
		history:        newOpHistory(DefaultHistorySize),
		started:        xsync.NewSyncedMap[string, time.Time](),
	}
}

// SetMessagingClient enables cross-replica OpCache sync. Once set, Set/
// SetBackend/DeleteUUID publish OpCacheEvent messages that peer OpCaches
// merge into their local maps. Call Start after this to subscribe.
func (m *OpCache) SetMessagingClient(nc messaging.Broadcaster) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nats = nc
}

// SetGalleryStore enables PostgreSQL-backed OpCache persistence.
// Set/SetBackend upsert the cache_key + is_backend_op columns; Start
// hydrates the in-memory maps from active rows so a freshly-started
// replica does not return an empty /api/operations payload while a peer
// is mid-install.
func (m *OpCache) SetGalleryStore(s *distributed.GalleryStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store = s
}

// Start hydrates the in-memory maps from PostgreSQL (if a store was wired)
// and subscribes to the broadcast subjects (if NATS was wired). It returns
// the first subscribe error; hydration errors are logged but non-fatal so
// the frontend still comes up.
//
// Safe to call exactly once after SetMessagingClient / SetGalleryStore. The
// ctx parameter is reserved for future cancellation — current subscriptions
// live for the lifetime of the OpCache and are released by Close.
func (m *OpCache) Start(_ context.Context) error {
	m.mu.RLock()
	store := m.store
	nc := m.nats
	m.mu.RUnlock()

	if store != nil {
		if err := m.hydrateFromStore(store); err != nil {
			xlog.Warn("OpCache hydrate failed; starting empty", "error", err)
		}
	}

	if nc == nil {
		return nil
	}

	startSub, err := messaging.SubscribeJSON(nc, messaging.SubjectGalleryOpStart, func(evt OpCacheEvent) {
		m.applyStart(evt)
	})
	if err != nil {
		return err
	}
	endSub, err := messaging.SubscribeJSON(nc, messaging.SubjectGalleryOpEnd, func(evt OpCacheEvent) {
		m.applyEnd(evt)
	})
	if err != nil {
		if uerr := startSub.Unsubscribe(); uerr != nil {
			xlog.Warn("failed to unsubscribe partial OpCache subscription", "error", uerr)
		}
		return err
	}

	m.mu.Lock()
	m.subs = append(m.subs, startSub, endSub)
	m.mu.Unlock()
	return nil
}

// Close drops all NATS subscriptions. Safe to call multiple times.
func (m *OpCache) Close() {
	m.mu.Lock()
	subs := m.subs
	m.subs = nil
	m.mu.Unlock()
	for _, s := range subs {
		if err := s.Unsubscribe(); err != nil {
			xlog.Warn("OpCache unsubscribe failed", "error", err)
		}
	}
}

func (m *OpCache) hydrateFromStore(store *distributed.GalleryStore) error {
	ops, err := store.ListActive()
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.CacheKey == "" {
			continue
		}
		m.status.Set(op.CacheKey, op.ID)
		if op.IsBackendOp {
			m.backendOps.Set(op.CacheKey, true)
		}
	}
	return nil
}

// applyStart merges an inbound OpStart event into the local maps. Idempotent:
// receiving our own broadcast is a harmless re-assignment of the same value.
func (m *OpCache) applyStart(evt OpCacheEvent) {
	if evt.CacheKey == "" || evt.JobID == "" {
		return
	}
	// A retry admitted on a peer arrives as a start event reusing the key, which
	// strands the stamp of whichever job the key pointed at here. Only the drop
	// half of stampStart runs: a replicated op deliberately carries no stamp and
	// reports as zero-length through recordTerminal's finish-time fallback.
	m.dropReplacedStamp(evt.CacheKey, evt.JobID)
	m.status.Set(evt.CacheKey, evt.JobID)
	if evt.IsBackend {
		m.backendOps.Set(evt.CacheKey, true)
	}
}

// applyEnd removes any entries whose jobID matches the event. Idempotent.
func (m *OpCache) applyEnd(evt OpCacheEvent) {
	if evt.JobID == "" {
		return
	}
	// Record before the keys go. The history ring dedupes by job ID, so the
	// originating replica recording locally and then receiving its own
	// broadcast still produces one entry.
	m.recordTerminal(evt.JobID, terminalPeer)
	for _, k := range m.status.Keys() {
		if m.status.Get(k) == evt.JobID {
			m.status.Delete(k)
			m.backendOps.Delete(k)
		}
	}
	// recordTerminal only drops the stamp on the path where it found a cache
	// key; an end event that overtakes the local Set finds none. The operation
	// is over cluster-wide either way, so the stamp goes unconditionally.
	m.started.Delete(evt.JobID)
}

func (m *OpCache) Set(key string, value string) {
	m.stampStart(key, value)
	m.status.Set(key, value)
	m.persistAndBroadcastStart(key, value, false)
}

// SetBackend sets a key-value pair and marks it as a backend operation
func (m *OpCache) SetBackend(key string, value string) {
	m.stampStart(key, value)
	m.status.Set(key, value)
	m.backendOps.Set(key, true)
	m.persistAndBroadcastStart(key, value, true)
}

// stampStart records when jobID started, so the history record can report a
// duration.
func (m *OpCache) stampStart(key, jobID string) {
	m.dropReplacedStamp(key, jobID)
	m.started.Set(jobID, time.Now())
}

// dropReplacedStamp forgets the start time of the job a cache key is about to
// stop pointing at. Retrying an operation reuses the key with a fresh job ID,
// so without this the map would grow for the lifetime of the process: the
// callers in ui_api.go are not uniformly guarded by Exists. Must run before
// status.Set, which is what the previous job ID is read from.
func (m *OpCache) dropReplacedStamp(key, jobID string) {
	if prev := m.status.Get(key); prev != "" && prev != jobID {
		m.started.Delete(prev)
	}
}

func (m *OpCache) persistAndBroadcastStart(key, value string, isBackend bool) {
	m.mu.RLock()
	store := m.store
	nc := m.nats
	m.mu.RUnlock()

	if store != nil {
		if err := store.UpsertCacheKey(value, key, isBackend); err != nil {
			xlog.Warn("OpCache failed to persist cache key", "job_id", value, "error", err)
		}
	}
	if nc != nil {
		if err := nc.Publish(messaging.SubjectGalleryOpStart, OpCacheEvent{
			JobID:     value,
			CacheKey:  key,
			IsBackend: isBackend,
		}); err != nil {
			xlog.Warn("OpCache failed to broadcast start", "job_id", value, "error", err)
		}
	}
}

// IsBackendOp returns true if the given key is a backend operation
func (m *OpCache) IsBackendOp(key string) bool {
	return m.backendOps.Get(key)
}

func (m *OpCache) Get(key string) string {
	return m.status.Get(key)
}

// terminalSource is the path that retired an operation. It exists for one
// decision: what a missing gallery status means. Locally it means the op was
// queued and removed before anything ran; on the peer path it means this
// replica never held the outcome, which is a different thing wearing the same
// signal.
type terminalSource int

const (
	terminalLocal terminalSource = iota
	terminalPeer
)

// recordTerminal appends a finished operation to the history ring. It must run
// BEFORE the cache entry is deleted: the gallery key is the only place the
// display name, the backend flag and the node scoping live.
//
// Safe to call for an unknown job ID (no key, no record) and safe to call
// twice for the same job (the ring dedupes), which is what makes it usable
// from both the local delete path and the NATS end event.
func (m *OpCache) recordTerminal(jobID string, src terminalSource) {
	if jobID == "" {
		return
	}

	key := ""
	for _, k := range m.status.Keys() {
		if m.status.Get(k) == jobID {
			key = k
			break
		}
	}
	if key == "" {
		return
	}

	// A replica that restarted mid-operation hydrates its cache keys from
	// PostgreSQL, but gallery statuses are in-memory only and come back empty.
	// The end broadcast then arrives with nothing to read the outcome from, and
	// guessing would file a successful install as cancelled. Record nothing:
	// absence beats wrong data in a "what just happened" view, and it is exactly
	// what this replica produced before the end event started recording.
	status := m.galleryService.GetStatus(jobID)
	if status == nil && src == terminalPeer {
		return
	}

	rec := OpRecord{
		ID:         key,
		JobID:      jobID,
		IsBackend:  m.backendOps.Get(key),
		TaskType:   "installation",
		Outcome:    OutcomeCompleted,
		FinishedAt: time.Now(),
	}
	// hydrateFromStore and applyStart populate status without a stamp, so an op
	// recovered from PostgreSQL or replicated from a peer has no start time.
	// Reporting the finish time makes such a record a zero-length operation
	// rather than one that appears to have run since year one.
	//
	// Read the stamp once and reject a zero value rather than testing Exists and
	// then reading: a concurrent recordTerminal for the same job can delete the
	// stamp between the two, and the read that follows returns the zero time,
	// which would overwrite the fallback with year one.
	rec.StartedAt = rec.FinishedAt
	if started := m.started.Get(jobID); !started.IsZero() {
		rec.StartedAt = started
	}

	rec.Name, rec.NodeID = operationDisplayName(key)

	// Outcome order matters: an error outweighs everything else, because an op
	// can carry both an error and an unfinished status and the failure is what
	// the user needs to see.
	//
	// An operation that left the cache while it was still unprocessed never got
	// to finish, so it is not a success. That is what the dismiss endpoint
	// produces when it fires on an op that is still in flight, and what a status
	// that exists but never started looks like. The cancel endpoint is already
	// covered by status.Cancelled, which CancelOperation sets synchronously
	// before the handler removes the entry.
	if status != nil {
		if status.Deletion {
			rec.TaskType = "deletion"
		} else if status.Rollback {
			rec.TaskType = TaskRollback
		} else if status.Upgrade {
			rec.TaskType = TaskUpgrade
		}
		rec.ErrorKey, rec.RolledBack, rec.Unconfirmed = status.ErrorKey, status.RolledBack, status.Unconfirmed
		rec.Warnings = status.Warnings
		switch {
		case status.Error != nil:
			rec.Outcome = OutcomeFailed
			rec.Error = status.Error.Error()
		case status.Cancelled || !status.Processed:
			rec.Outcome = OutcomeCancelled
		}
	} else {
		// Queued but never started, then removed.
		rec.Outcome = OutcomeCancelled
	}

	m.history.add(rec)
	m.started.Delete(jobID)
}

// History returns finished operations, newest first: the change log when the
// server keeps one, else what this process or the gallery store remembers.
func (m *OpCache) History() []OpRecord {
	if m.galleryService != nil {
		if s := m.galleryService.changeStore(); s != nil {
			recs, err := s.Finished()
			if err == nil {
				out := make([]OpRecord, 0, len(recs))
				for _, r := range recs {
					out = append(out, recordFromChange(r))
				}
				return out
			}
			xlog.Warn("Could not read the change log; falling back to the operations in memory", "error", err)
		}
	}
	return m.recentHistory()
}

// recentHistory is the history without a change log.
//
// With a gallery store wired the record comes from PostgreSQL, so every replica
// answers with the same history: the in-memory ring only holds what this
// replica happened to serve, which makes the page's contents depend on which
// replica the poll was routed to and leaves a replica added by a scale-out or a
// rolling deploy blank forever.
func (m *OpCache) recentHistory() []OpRecord {
	m.mu.RLock()
	store := m.store
	m.mu.RUnlock()

	if store == nil {
		return m.history.list()
	}

	ops, err := store.ListTerminal(DefaultHistorySize)
	if err != nil {
		// A transient database failure must not blank the page. The ring holds
		// a subset of the same record, so it is a strictly better answer than
		// nothing.
		xlog.Warn("OpCache failed to read the operation record; falling back to the local ring", "error", err)
		return m.history.list()
	}

	records := make([]OpRecord, 0, len(ops))
	for _, op := range ops {
		records = append(records, recordFromStore(op))
	}
	return records
}

// ClearHistory empties the record. Live operations are untouched.
//
// With a gallery store wired this clears the record for the whole cluster,
// which is the only way "Clear history" can mean anything: clearing one
// replica's ring leaves the record to reappear on the next poll routed
// elsewhere.
//
// The error is returned rather than logged because the caller is an HTTP
// handler and the rows are what the next read returns: reporting success on a
// failed delete makes the record vanish from the page and come straight back on
// the next fetch, with nothing said about why.
func (m *OpCache) ClearHistory() error {
	if m.galleryService != nil {
		if s := m.galleryService.changeStore(); s != nil {
			if err := s.ClearFinished(); err != nil {
				return fmt.Errorf("clearing the change log: %w", err)
			}
		}
	}
	m.mu.RLock()
	store := m.store
	m.mu.RUnlock()

	if store == nil {
		m.history.clear()
		return nil
	}

	// Store first: the ring is only ever a fallback for a failed read, so
	// emptying it before the rows are confirmed gone would report an empty
	// record while the real one is still there.
	if err := store.ClearTerminal(); err != nil {
		return fmt.Errorf("clearing the persisted operation record: %w", err)
	}
	m.history.clear()
	return nil
}

func (m *OpCache) DeleteUUID(uuid string) {
	// Before the keys go: they carry the name and the backend flag.
	m.recordTerminal(uuid, terminalLocal)
	if m.galleryService != nil {
		m.galleryService.ForgetInstallRequest(uuid)
	}

	deleted := false
	for _, k := range m.status.Keys() {
		if m.status.Get(k) == uuid {
			m.status.Delete(k)
			m.backendOps.Delete(k) // Also clean up the backend flag
			deleted = true
		}
	}
	if !deleted {
		return
	}
	m.mu.RLock()
	nc := m.nats
	m.mu.RUnlock()
	if nc != nil {
		if err := nc.Publish(messaging.SubjectGalleryOpEnd, OpCacheEvent{JobID: uuid}); err != nil {
			xlog.Warn("OpCache failed to broadcast end", "job_id", uuid, "error", err)
		}
	}
}

func (m *OpCache) Map() map[string]string {
	return m.status.Map()
}

func (m *OpCache) Exists(key string) bool {
	return m.status.Exists(key)
}

// ResolveAddonFailure retires a previous package failure after a direct
// install or removal. Queued replacements already share the same cache key.
// DeleteUUID preserves the failed outcome in history and informs peers.
func (m *OpCache) ResolveAddonFailure(id string) {
	job := m.Get(AddonOpKey(id))
	if job == "" {
		return
	}
	if status := m.galleryService.GetStatus(job); status != nil && status.Processed && status.Error != nil {
		m.DeleteUUID(job)
	}
}

func (m *OpCache) GetStatus() (map[string]string, map[string]string) {
	taskTypes := map[string]string{}
	processingModelsData := map[string]string{}

	// Iterate a snapshot (Keys() copies) and build a fresh result map. We must
	// NOT delete from m.Map() during the range: Map() returns the live internal
	// map by reference, so a bare delete here would be an unsynchronized write
	// to a map four HTTP handlers read every ~1s — a concurrent-map-write crash.
	// Collect evictions and apply them via the locked DeleteUUID after the loop.
	var evict []string
	for _, k := range m.status.Keys() {
		v := m.status.Get(k)
		if v == "" {
			continue // raced with a concurrent Delete
		}
		status := m.galleryService.GetStatus(v)
		// Terminal ops must not keep showing as "processing". Cleanup was
		// previously only triggered by a client polling /api/backends/job/:uid,
		// but the Manage-page Reinstall/Upgrade buttons never poll, so completed
		// ops leaked into processingBackends forever and the card spun
		// "reinstalling" indefinitely. Evict here on the list read (the UI always
		// calls this). DeleteUUID broadcasts the eviction so peer replicas converge.
		//
		// We evict ONLY a clean success (progress 100 + "completed", matching the
		// job-poll's historical delete condition) or a cancellation. Deliberately
		// NOT evicted:
		//   - failed ops (Error != nil): kept so /api/operations can surface the
		//     error and offer Dismiss.
		//   - the ErrWorkerStillInstalling soft-path (Processed=true, Error=nil,
		//     progress != 100): the worker is still installing in the background
		//     and the reconciler confirms the real outcome later — evicting it
		//     would hide an install that may still fail.
		if status != nil && status.Processed &&
			((status.Progress == 100 && status.Message == MessageCompleted) || status.Cancelled) {
			evict = append(evict, v)
			continue
		}
		processingModelsData[k] = v
		taskTypes[k] = "Installation"
		if status != nil && status.Deletion {
			taskTypes[k] = "Deletion"
		} else if status == nil {
			taskTypes[k] = "Waiting"
		}
	}

	for _, v := range evict {
		m.DeleteUUID(v)
	}

	return processingModelsData, taskTypes
}

// operationDisplayName reduces an operation key to what the record shows: the
// node prefix ("node:<nodeID>:") detached into a node ID the page reports
// separately, and the gallery prefix ("<gallery>@") dropped.
//
// The in-memory ring and the store-backed record both go through this, so the
// same operation cannot end up named two different ways depending on which
// source answered.
func operationDisplayName(key string) (name, nodeID string) {
	name = key
	if id, ok := ParseAddonOpKey(key); ok {
		return id, ""
	}
	if id, ok := ParsePluginOpKey(key); ok {
		return id, ""
	}
	if id, backend, ok := ParseNodeScopedKey(key); ok {
		nodeID = id
		name = backend
	}
	if _, after, found := strings.Cut(name, "@"); found {
		name = after
	}
	return name, nodeID
}

// NodeScopedKeyPrefix is the opcache key prefix used by InstallBackendOnNodeEndpoint
// so per-node installs do not collide on the bare backend name. Format:
// "node:<nodeID>:<backend>". Read by /api/operations to extract nodeID for the UI.
const NodeScopedKeyPrefix = "node:"

// NodeScopedKey returns the opcache key for a node-scoped backend operation.
// The prefix lets ParseNodeScopedKey detach the nodeID back out so the
// operations endpoint can surface it without storing nodeID separately.
func NodeScopedKey(nodeID, backend string) string {
	return NodeScopedKeyPrefix + nodeID + ":" + backend
}

// ParseNodeScopedKey extracts (nodeID, backend) from a key built by NodeScopedKey.
// Returns ok=false for keys that lack the prefix or are missing the nodeID or
// backend segment. Backend names containing colons are preserved because we
// split on the first colon after the prefix only.
func ParseNodeScopedKey(key string) (nodeID, backend string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(key, NodeScopedKeyPrefix)
	if !hasPrefix {
		return "", "", false
	}
	nodeID, backend, ok = strings.Cut(rest, ":")
	if !ok || nodeID == "" || backend == "" {
		return "", "", false
	}
	return nodeID, backend, true
}
