package workerctl

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/sanitize"
)

// BackendInstallRequest is the payload for a backend.install control request.
type BackendInstallRequest struct {
	// EnvVars is a complete per-process snapshot. nil means a legacy caller;
	// a non-nil empty map explicitly removes previous model overrides.
	EnvVars          map[string]string `json:"-"`
	Backend          string            `json:"backend"`
	ModelID          string            `json:"model_id,omitempty"`
	BackendGalleries string            `json:"backend_galleries,omitempty"`
	// URI is set for external installs (OCI image, URL, or path). When non-empty
	// the worker routes to InstallExternalBackend instead of the gallery lookup.
	URI   string `json:"uri,omitempty"`
	Name  string `json:"name,omitempty"`
	Alias string `json:"alias,omitempty"`
	// ReplicaIndex selects which slot on the worker this load occupies, so two
	// concurrent backend.install requests for the same model land on distinct
	// gRPC processes and ports. Workers older than this field treat it as 0
	// (single-replica behavior: no collision because the controller never
	// asks for replica > 0 on a node whose MaxReplicasPerModel is 1).
	ReplicaIndex int32 `json:"replica_index,omitempty"`
	// Force is retained on the wire only for backward compatibility with
	// pre-2026-05-08 masters that did not know about backend.upgrade. New
	// callers MUST send to messaging.SubjectNodeBackendUpgrade instead. Workers continue
	// to honor Force=true here so a rolling update with new master + old
	// worker still works (the master's install fallback path also uses this
	// when backend.upgrade finds no route to the worker).
	Force bool `json:"force,omitempty"`
	// OpID identifies the admin-side operation. When non-empty the worker
	// publishes BackendInstallProgressEvent values to
	// messaging.SubjectNodeBackendInstallProgress(nodeID, OpID) while the install is
	// running, debounced to roughly 250ms. Empty means the caller is a
	// reconciler-driven retry that does not need progress streamed.
	OpID string `json:"op_id,omitempty"`
	// OperationID names the load this install belongs to (the load job
	// generation). With it the worker tracks the load as an operation it can
	// bound: it kills the backend when renewals stop or the deadline passes.
	// Workers older than this field ignore it. Empty means a controller older
	// than this field: the worker then tracks an anonymous operation.
	OperationID string `json:"operation_id,omitempty"`
	// DeadlineMs is the longest the load may run, as a duration in
	// milliseconds, not a timestamp, so worker clock skew does not matter. The
	// worker converts it to its own monotonic deadline when the request
	// arrives. Zero means the worker's default.
	DeadlineMs int64 `json:"deadline_ms,omitempty"`
}

// BackendInstallReply is the response from a backend.install control request.
type BackendInstallReply struct {
	Success bool   `json:"success"`
	Address string `json:"address,omitempty"` // gRPC address of the backend process (host:port)
	Error   string `json:"error,omitempty"`
	// ProcessInstance identifies this incarnation of the backend process, so a
	// later stop cannot hit a replacement that took the same port.
	ProcessInstance string `json:"process_instance,omitempty"`
	// ReportsOperations is true on a worker that tracks load operations. A reply
	// without it comes from a worker that predates them: it cannot confirm a
	// stop, so the controller stops its process by exact address and holds the
	// model for the load deadline. The capability belongs to the worker, not to
	// the transport.
	ReportsOperations bool `json:"reports_operations,omitempty"`
	// ShuttingDown is set on a refusal from a worker that shuts down. The
	// install did not run and will not: the controller places the load on
	// another node.
	ShuttingDown bool `json:"shutting_down,omitempty"`
}

// ErrWorkerShuttingDownMsg is the error text of an install or upgrade that a
// worker refused because it shuts down.
const ErrWorkerShuttingDownMsg = "the worker is shutting down"

// BackendUpgradeRequest is the payload for a backend.upgrade control request.
// It is intentionally a strict subset of BackendInstallRequest: there is no
// Force field because the upgrade subject IS the force semantics; no ModelID
// because upgrade is backend-scoped (it stops every replica using the binary
// before re-installing). Per-replica restart happens on the next routine load.
type BackendUpgradeRequest struct {
	Backend          string `json:"backend"`
	BackendGalleries string `json:"backend_galleries,omitempty"`
	URI              string `json:"uri,omitempty"`
	Name             string `json:"name,omitempty"`
	Alias            string `json:"alias,omitempty"`
	// ReplicaIndex is informational: upgrade stops all replicas regardless,
	// but the field lets future per-replica metadata (e.g. progress reporting
	// scoped to a slot) ride the same wire without a v3 type.
	ReplicaIndex int32 `json:"replica_index,omitempty"`
	// OpID identifies the admin-side operation. When non-empty the worker
	// publishes BackendInstallProgressEvent values to
	// messaging.SubjectNodeBackendInstallProgress(nodeID, OpID) while the force-reinstall
	// runs, so the master can stream per-node progress for upgrades exactly as
	// it already does for installs (an upgrade IS a force-reinstall, so the
	// install-progress subject is reused rather than minting a new one; that adds no new
	// NATS permission or rolling-update compat surface). Empty on legacy callers.
	OpID string `json:"op_id,omitempty"`
	// KeepPrevious asks the worker to keep the build it replaces, as the only
	// one, for backend.previous. A frontend older than this field sends
	// nothing, and the worker then keeps none.
	KeepPrevious bool `json:"keep_previous,omitempty"`
}

// The actions of backend.previous.
const (
	// PreviousRollBack puts the kept build back.
	PreviousRollBack = "rollback"
	// PreviousForget removes the kept build.
	PreviousForget = "forget"
	// PreviousRelease ends the hold a roll back put on the installed build.
	PreviousRelease = "release"
)

// BackendPreviousRequest is the payload of a backend.previous control request:
// it acts on the previous build that the worker keeps of a backend. A frontend
// sends it only to a worker whose backend.list says KeepsPrevious.
type BackendPreviousRequest struct {
	// Backend is the installed backend, by the name backend.list gives it.
	Backend string `json:"backend"`
	// Action is rollback, forget or release.
	Action string `json:"action"`
	// OpID is the operation that asks.
	OpID string `json:"op_id,omitempty"`
}

// PreviousBuild is the previous build that a worker keeps of a backend.
type PreviousBuild struct {
	Version    string    `json:"version,omitempty"`
	Digest     string    `json:"digest,omitempty"`
	ReplacedAt time.Time `json:"replaced_at"`
	// ChangeID is the operation that replaced it.
	ChangeID string `json:"change_id,omitempty"`
	Newer    bool   `json:"newer,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// BackendUpgradeReply is the answer of backend.upgrade. It advertises no
// address: the processes the upgrade stopped are started again on new ports
// (RestartedProcessKeys) with no model loaded, and the next routine load
// learns the address through backend.install.
//
// The worker keeps the build it had until the new build starts from its final
// path (a candidate start with the readiness check of a model load). When the
// new build does not start, the worker puts the previous build back and
// answers Success false, Code "start" and RolledBack true. The fields travel
// the same way on every route (NATS, and the tunnel over a websocket or P2P).
// Frontend and workers are upgraded together: a worker that does not send
// Code is not supported.
type BackendUpgradeReply struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`

	// Code is the gallery.UpgradeFailureCode of a failed upgrade ("download",
	// "verify", "swap", "start", "not_installed", "no_update", "unknown").
	// Empty when Success is true.
	Code string `json:"code,omitempty"`
	// RolledBack is true when the new build was in place, failed, and the
	// previous build was restored and registered again: the node runs the
	// version it ran before the upgrade.
	RolledBack bool `json:"rolled_back,omitempty"`
	// Verified is true when the new build passed the candidate start. A
	// candidate start proves the process starts and answers a health check,
	// not that a model loads on the GPU. It is false for an upgrade that did
	// not replace an installed build (nothing to keep, so nothing checked).
	Verified bool `json:"verified,omitempty"`
	// Cause is the end of the output of the failed candidate start, bounded
	// (CauseLimit bytes) and on one line, so the reason a build did not
	// start reaches the frontend. Empty when there is none.
	Cause string `json:"cause,omitempty"`
	// RestartedProcessKeys lists the stopped processes that the worker
	// started again after the upgrade (on the build in place then: the new
	// one, or the restored one). They hold no model until the next load.
	RestartedProcessKeys []string `json:"restarted_process_keys,omitempty"`
	// RestartError says why some stopped processes could not be started
	// again. The next load starts them; it does not fail the upgrade.
	RestartError string `json:"restart_error,omitempty"`

	// StoppedProcessKeys / ReportsStoppedProcesses carry the same
	// stale-row-invalidation contract as on BackendDeleteReply; an upgrade
	// force-stops every process using the binary and starts none back up, so it
	// recycles ports exactly the way a delete does. See that type for why the
	// boolean is not redundant with an empty list.
	StoppedProcessKeys      []string `json:"stopped_process_keys,omitempty"`
	ReportsStoppedProcesses bool     `json:"reports_stopped_processes,omitempty"`
}

// BackendListRequest is the payload for a backend.list control request.
type BackendListRequest struct{}

// BackendListReply is the response from a backend.list control request.
type BackendListReply struct {
	Backends []NodeBackendInfo `json:"backends"`
	Error    string            `json:"error,omitempty"`
	// KeepsPrevious says that this worker can keep the build an upgrade
	// replaces, and serves backend.previous. A worker older than this field
	// does neither.
	KeepsPrevious bool `json:"keeps_previous,omitempty"`
}

// NodeBackendInfo describes a backend installed on a worker node.
type NodeBackendInfo struct {
	Name     string `json:"name"`
	IsSystem bool   `json:"is_system"`
	IsMeta   bool   `json:"is_meta"`
	// Alias is the alternative name a model config may use for this
	// backend. The worker resolves it on its own disk when it loads the
	// model; the frontend needs it only to judge whether such a model can
	// run anywhere in the cluster. It rides on the concrete's own row, so
	// upgrade detection still sees one row per installed backend.
	Alias       string `json:"alias,omitempty"`
	InstalledAt string `json:"installed_at,omitempty"`
	GalleryURL  string `json:"gallery_url,omitempty"`
	// Version, URI and Digest enable cluster-wide upgrade detection:
	// without them, the frontend cannot tell whether the installed OCI
	// image matches the gallery entry, and upgrades silently never surface.
	Version string `json:"version,omitempty"`
	URI     string `json:"uri,omitempty"`
	Digest  string `json:"digest,omitempty"`
	// Held is true when a roll back holds the backend at this build.
	Held bool `json:"held,omitempty"`
	// Previous is the build the worker keeps for a roll back, nil when none.
	Previous *PreviousBuild `json:"previous,omitempty"`
}

// BackendStopRequest controls worker-side process shutdown. Force skips the
// best-effort Free RPC so a backend stuck serving a request can still be
// terminated by the watchdog.
type BackendStopRequest struct {
	Backend string `json:"backend"`
	Force   bool   `json:"force,omitempty"`
	// Reason goes into the record of each process (model.StopReason). Optional.
	Reason string `json:"reason,omitempty"`
}

// BackendStopReply is the worker's answer to a backend.stop request.
//
// backend.stop had no reply until this type existed. The controller published
// and returned success as soon as the local publish succeeded, so a stop that
// killed nothing, and a stop that failed outright, both looked identical to a
// stop that worked. An operator calling the unload endpoint got HTTP 200 while
// the backend kept running and holding its VRAM.
type BackendStopReply struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`

	// StoppedProcessKeys names every `modelID#replica` process the worker
	// terminated while serving this request.
	StoppedProcessKeys []string `json:"stopped_process_keys,omitempty"`

	// ReportsStoppedProcesses distinguishes "this worker enumerates what it
	// stopped and stopped nothing" from "this worker predates the field", the
	// same way BackendDeleteReply does. Both send an empty list and only the
	// first is authoritative, so a controller that cannot tell them apart would
	// read silence as a completed stop, the exact conclusion this reply exists
	// to prevent.
	ReportsStoppedProcesses bool `json:"reports_stopped_processes,omitempty"`
}

// BackendDeleteRequest is the payload for a backend.delete control request.
type BackendDeleteRequest struct {
	Backend string `json:"backend"`
}

// BackendDeleteReply is the response from a backend.delete control request.
type BackendDeleteReply struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`

	// StoppedProcessKeys names every `modelID#replica` process the worker
	// terminated while serving this delete. Stopping a process returns its gRPC
	// port to the worker's allocator, so any NodeModel row still pointing at
	// that address becomes a live misroute the moment an unrelated backend
	// binds the recycled port: probeHealth verifies liveness, not identity, so
	// the request is served by the wrong backend rather than failing. The
	// controller uses these keys to drop the rows eagerly.
	StoppedProcessKeys []string `json:"stopped_process_keys,omitempty"`

	// ReportsStoppedProcesses distinguishes "this worker enumerates what it
	// stopped and stopped nothing" from "this worker predates the field". Both
	// send an empty list, and only the first is authoritative. Without this
	// flag a controller cannot tell them apart and would eventually be tempted
	// to read silence as a completed cleanup, which is precisely the wrong
	// conclusion against an older worker.
	ReportsStoppedProcesses bool `json:"reports_stopped_processes,omitempty"`
}

// MarshalJSON omits legacy snapshots without collapsing an explicit empty map.
func (r BackendInstallRequest) MarshalJSON() ([]byte, error) {
	type wire BackendInstallRequest
	var env *map[string]string
	if r.EnvVars != nil {
		env = &r.EnvVars
	}
	return json.Marshal(struct {
		wire
		EnvVars *map[string]string `json:"env_vars,omitempty"`
	}{wire(r), env})
}

func (r *BackendInstallRequest) UnmarshalJSON(data []byte) error {
	type wire BackendInstallRequest
	var decoded struct {
		wire
		EnvVars map[string]string `json:"env_vars"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = BackendInstallRequest(decoded.wire)
	r.EnvVars = decoded.EnvVars
	return nil
}

// Sanitize bounds and cleans the free-text fields of a reply on receipt.
// The worker bounds Cause and RestartError itself, but the frontend must not
// trust that: a compromised or an older worker can send megabytes, markup or
// a credential, which would reach the operation status, the run item, the
// database and the context of the assistant. Each of Error, Cause and
// RestartError keeps its last CauseLimit bytes (BoundCause) and is then
// cleaned as every run text is (sanitize.Text).
func (r *BackendUpgradeReply) Sanitize() {
	if r == nil {
		return
	}
	r.Error = boundReplyText(r.Error)
	r.Cause = boundReplyText(r.Cause)
	r.RestartError = boundReplyText(r.RestartError)
}

func boundReplyText(s string) string {
	if s == "" {
		return s
	}
	return sanitize.Text(BoundCause(s), CauseLimit)
}

// CauseLimit bounds BackendUpgradeReply.Cause in bytes.
const CauseLimit = 512

// BoundCause makes s fit BackendUpgradeReply.Cause: control characters are
// dropped, lines are joined with "; " and only the last CauseLimit bytes are
// kept, because the end of a process output says why it stopped.
func BoundCause(s string) string {
	out := sanitize.JoinLines(s)
	if len(out) <= CauseLimit {
		return out
	}
	out = out[len(out)-CauseLimit:]
	// Do not start in the middle of a rune.
	for len(out) > 0 && !utf8.RuneStart(out[0]) {
		out = out[1:]
	}
	return out
}
