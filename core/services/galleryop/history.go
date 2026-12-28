package galleryop

import (
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/xlog"
)

// DefaultHistorySize bounds the in-memory record of finished operations, which
// answers only when the change log (distributed.ChangeLogStore) cannot.
const DefaultHistorySize = 50

// OpRecord is a finished operation. Field names match the JSON the Activity
// page consumes, so the handler can return the slice unwrapped.
type OpRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	JobID     string `json:"jobID"`
	IsBackend bool   `json:"isBackend"`
	NodeID    string `json:"nodeID,omitempty"`
	// IsAddon and IsPlugin tell an add-on or a plugin from a model.
	IsAddon     bool   `json:"isAddon,omitempty"`
	IsPlugin    bool   `json:"isPlugin,omitempty"`
	TaskType    string `json:"taskType"`
	Outcome     string `json:"outcome"`
	Error       string `json:"error,omitempty"`
	ErrorKey    string `json:"errorKey,omitempty"`
	RolledBack  bool   `json:"rolledBack,omitempty"`  // a failed backend upgrade put the previous build back
	Unconfirmed bool   `json:"unconfirmed,omitempty"` // the outcome of a backend upgrade is not known
	// Warnings are what the operation noted without failing, such as a GGUF
	// scan finding. Only the in-memory record carries them.
	Warnings []string `json:"warnings,omitempty"`
	// FromVersion and ToVersion are the versions before and after, and Source
	// and UserID say who asked. Each is empty when the server does not know it,
	// as for every operation from before the change log.
	FromVersion string `json:"fromVersion,omitempty"`
	ToVersion   string `json:"toVersion,omitempty"`
	Source      Source `json:"source,omitempty"`
	UserID      string `json:"userID,omitempty"`
	// InRun is an operation of an upgrade run, which keeps it too.
	InRun bool `json:"inRun,omitempty"`
	// WasPaused is an install that was paused, so its time is not its length.
	WasPaused bool `json:"wasPaused,omitempty"`
	// Imported is an install from a URL or a config: its name is in no gallery,
	// so it cannot be asked for again by it.
	Imported   bool      `json:"imported,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
}

// TaskUpgrade is the task type of a backend upgrade, in a record and in the
// /api/operations payload. The others are "installation" and "deletion".
const TaskUpgrade = "upgrade"

// TaskRollback is the task type of a roll back to the previous version.
const TaskRollback = "rollback"

// Outcome values.
const (
	OutcomeCompleted = "completed"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
)

// IsDeleteOpType reports whether a persisted op_type describes a removal, and
// IsBackendOpType whether it describes a backend rather than a model.
//
// Every reader that discriminates on op_type goes through these. Testing for
// one specific value instead is how a backend removal came to be reported as an
// installation: adding a fourth op_type has to be visible to every consumer at
// once, not silently default to "install" in whichever one was missed.
func IsDeleteOpType(opType string) bool  { return strings.HasSuffix(opType, "_delete") }
func IsBackendOpType(opType string) bool { return strings.HasPrefix(opType, "backend_") }
func IsUpgradeOpType(opType string) bool { return strings.HasSuffix(opType, "_upgrade") }
func IsRollbackOpType(opType string) bool {
	return strings.HasSuffix(opType, "_rollback")
}

// recordFromStore maps a persisted gallery operation onto the record shape the
// Changes page consumes, so the store-backed and ring-backed reads of the same
// operation are indistinguishable to the page.
func recordFromStore(op distributed.GalleryOperationRecord) OpRecord {
	// UpsertCacheKey lands when the request is admitted, which is after the row
	// exists: an operation that failed in between has a row and no cache key.
	// The gallery element name is what it was asked for by, and is the closest
	// stand-in the row carries.
	key := op.CacheKey
	if key == "" {
		key = op.GalleryElementName
	}
	name, nodeID := operationDisplayName(key)

	rec := OpRecord{
		ID:   key,
		Name: name,
		// IsBackendOp is only ever written by UpsertCacheKey, so the same rows
		// that need the name fallback above would report a backend operation as
		// a model one. op_type is written by a different path and answers the
		// same question, so either signal is enough.
		IsBackend:   op.IsBackendOp || IsBackendOpType(op.OpType),
		JobID:       op.ID,
		NodeID:      nodeID,
		TaskType:    "installation",
		Error:       op.Error,
		ErrorKey:    op.ErrorKey,
		RolledBack:  op.RolledBack,
		Unconfirmed: op.Unconfirmed,
		StartedAt:   op.CreatedAt,
		FinishedAt:  op.UpdatedAt,
	}
	if IsDeleteOpType(op.OpType) {
		rec.TaskType = "deletion"
	} else if IsUpgradeOpType(op.OpType) {
		rec.TaskType = TaskUpgrade
	} else if IsRollbackOpType(op.OpType) {
		rec.TaskType = TaskRollback
	}

	// ListTerminal only returns these three statuses, and they are the same
	// three strings as the Outcome constants. Mapping them explicitly means a
	// status that is somehow neither gets logged rather than quietly filed as a
	// success.
	switch op.Status {
	case OutcomeFailed:
		rec.Outcome = OutcomeFailed
	case OutcomeCancelled:
		rec.Outcome = OutcomeCancelled
	case OutcomeCompleted:
		rec.Outcome = OutcomeCompleted
	default:
		xlog.Warn("unknown terminal gallery operation status; recording it as completed",
			"job_id", op.ID, "status", op.Status)
		rec.Outcome = OutcomeCompleted
	}
	return rec
}

// opHistory is a bounded, deduped ring of finished operations, oldest first.
// It knows nothing about jobs or statuses so it can be tested on its own.
type opHistory struct {
	mu      sync.Mutex
	records []OpRecord
	seen    map[string]struct{}
	limit   int
}

func newOpHistory(limit int) *opHistory {
	return &opHistory{
		records: make([]OpRecord, 0, limit),
		seen:    make(map[string]struct{}, limit),
		limit:   limit,
	}
}

// add appends rec unless its job ID was already recorded. Returns false when
// the record was a duplicate. The originating replica both evicts locally and
// receives its own NATS end broadcast, so without this every distributed
// operation would be recorded twice.
func (h *opHistory) add(rec OpRecord) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, dup := h.seen[rec.JobID]; dup {
		return false
	}
	h.seen[rec.JobID] = struct{}{}
	h.records = append(h.records, rec)

	// Drop the evicted record's job ID alongside it, so seen stays bounded by
	// limit rather than growing for the lifetime of the process. A duplicate
	// arriving 50 operations late would be re-added, which is both vanishingly
	// unlikely and harmless.
	for len(h.records) > h.limit {
		delete(h.seen, h.records[0].JobID)
		h.records = h.records[1:]
	}
	return true
}

// list returns a newest-first copy, so callers cannot mutate the ring and the
// page does not have to sort.
func (h *opHistory) list() []OpRecord {
	h.mu.Lock()
	defer h.mu.Unlock()

	out := make([]OpRecord, 0, len(h.records))
	for i := len(h.records) - 1; i >= 0; i-- {
		out = append(out, h.records[i])
	}
	return out
}

func (h *opHistory) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.records = h.records[:0]
	h.seen = make(map[string]struct{}, h.limit)
}
