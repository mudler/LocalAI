package messaging

import (
	"strings"
	"time"
)

// sanitizeSubjectToken replaces NATS-reserved characters in a subject token.
// NATS uses '.' as hierarchy delimiter and '*'/'>' as wildcards.
func sanitizeSubjectToken(s string) string {
	r := strings.NewReplacer(".", "-", "*", "-", ">", "-", " ", "-", "\t", "-", "\n", "-")
	return r.Replace(s)
}

// NATS subject constants for the distributed architecture.
// Following the notetaker pattern: <entity>.<action>

// Status Updates (Pub/Sub — all subscribers get every message, for SSE bridging)
const (
	subjectFineTunePrefix = "finetune."
	subjectGalleryPrefix  = "gallery."
)

// MCP Tool Execution (Request-Reply via NATS — load-balanced across agent workers)
const (
	SubjectMCPToolExecute = "mcp.tools.execute"
	SubjectMCPDiscovery   = "mcp.discovery"
	QueueAgentWorkers     = "agent-workers"
)

// subjectMCPPrefix is the root of the agent RPC subjects.
const subjectMCPPrefix = "mcp."

// SubjectNodeMCPToolExecute is the MCP tool call of one agent worker. A call
// that names a node goes here; a call that does not goes to the queue group on
// SubjectMCPToolExecute.
func SubjectNodeMCPToolExecute(nodeID string) string {
	return subjectMCPPrefix + sanitizeSubjectToken(nodeID) + ".tools.execute"
}

// SubjectNodeMCPDiscovery is the MCP discovery of one agent worker, as
// SubjectNodeMCPToolExecute is its tool call.
func SubjectNodeMCPDiscovery(nodeID string) string {
	return subjectMCPPrefix + sanitizeSubjectToken(nodeID) + ".discovery"
}

// SubjectChatStart is the chat start: a request over the peer link to one
// chat worker that the frontend picks from the node list. The worker runs the
// turn and replies whether it started or queued the message. The turn's events
// and stop keep using the chats.events and chats.control subjects.
const SubjectChatStart = "chats.start"

// SubjectAddonHostOp is a host operation of an add-on that a dedicated add-on
// owner hands to a frontend: the owner runs no chats and no models, so a run
// of a saved agent, a post into a conversation and a model call are done by a
// frontend, as the person. A request over the peer link to one frontend that
// the owner picks from the live replicas.
const SubjectAddonHostOp = "chats.addon.hostop"

// SubjectFineTuneProgress returns the NATS subject for fine-tune progress.
func SubjectFineTuneProgress(jobID string) string {
	return subjectFineTunePrefix + sanitizeSubjectToken(jobID) + ".progress"
}

// SubjectGalleryProgress returns the NATS subject for gallery download progress.
func SubjectGalleryProgress(opID string) string {
	return subjectGalleryPrefix + sanitizeSubjectToken(opID) + ".progress"
}

// SubjectStagingProgress returns the NATS subject a frontend replica publishes
// file-staging progress on. Staging progress is otherwise per-process state
// (the SmartRouter's in-memory StagingTracker), so without this broadcast a
// /api/operations poll that round-robins onto a replica that did not originate
// the staging op sees nothing - the progress row flickers in multi-replica
// deployments. Peers subscribe to the wildcard and merge.
func SubjectStagingProgress(modelID string) string {
	return subjectStagingPrefix + sanitizeSubjectToken(modelID) + ".progress"
}

const subjectStagingPrefix = "staging."

// SubjectStagingProgressWildcard matches every replica's staging-progress
// broadcasts so a peer can mirror staging ops it did not originate.
const SubjectStagingProgressWildcard = "staging.*.progress"

// SubjectGalleryOpStart and SubjectGalleryOpEnd are broadcast subjects for the
// in-memory OpCache lifecycle. Frontend replicas publish to these when an
// admin admits a new install/delete (Start) and when an operation is
// dismissed (End), so peer replicas can keep their OpCache in sync without
// hitting PostgreSQL on every UI poll.
const (
	SubjectGalleryOpStart = "gallery.opcache.start"
	SubjectGalleryOpEnd   = "gallery.opcache.end"
)

// Control Signals (Pub/Sub — targeted cancellation)
const (
	subjectFineTuneCancelPrefix = "finetune."
	subjectGalleryCancelPrefix  = "gallery."
	subjectResponseCancelPrefix = "responses."
)

// Wildcard subjects for NATS subscriptions that match all IDs.
const (
	SubjectGalleryCancelWildcard   = "gallery.*.cancel"
	SubjectGalleryProgressWildcard = "gallery.*.progress"
	SubjectResponseCancelWildcard  = "responses.*.cancel"
)

// SubjectFineTuneCancel returns the NATS subject to stop fine-tuning.
func SubjectFineTuneCancel(jobID string) string {
	return subjectFineTuneCancelPrefix + sanitizeSubjectToken(jobID) + ".cancel"
}

// SubjectGalleryCancel returns the NATS subject to cancel a gallery download.
func SubjectGalleryCancel(opID string) string {
	return subjectGalleryCancelPrefix + sanitizeSubjectToken(opID) + ".cancel"
}

// SubjectResponseCancel returns the NATS subject used to cancel an in-flight
// Open Responses generation. Only the replica that created the response holds
// its context.CancelFunc, so a cancel that lands on any other replica is
// broadcast here and applied by whichever replica actually owns the function.
// Broadcast rather than request/reply on purpose: if the owner crashed or was
// scaled down, nobody answers and the caller must not block waiting for a
// reply that will never come.
func SubjectResponseCancel(responseID string) string {
	return subjectResponseCancelPrefix + sanitizeSubjectToken(responseID) + ".cancel"
}

// Node Backend Lifecycle (Pub/Sub — targeted to specific nodes)
//
// These subjects control the backend *process* lifecycle on a serve-backend node,
// mirroring how the local ModelLoader uses startProcess() / deleteProcess().
//
// Model loading (LoadModel gRPC) is done via direct gRPC calls to the node's
// address — no NATS needed for that, same as local mode.
const (
	subjectNodePrefix = "nodes."
)

// SubjectNodeBackendInstall tells a worker node to install a backend and start its gRPC process.
// Uses NATS request-reply: the SmartRouter sends the request, the worker installs
// the backend from gallery (if not already installed), starts the gRPC process,
// and replies when ready.
func SubjectNodeBackendInstall(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.install"
}

// SubjectNodeBackendUpgrade tells a worker node to force-reinstall a backend
// from the gallery, stop every running process for that backend, and restart.
// Uses NATS request-reply with a long deadline (gallery image pulls can take
// many minutes on slow links). Routine model loads use SubjectNodeBackendInstall
// instead — this subject exists so the slow path doesn't head-of-line-block
// the fast one through a shared subscription goroutine.
func SubjectNodeBackendUpgrade(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.upgrade"
}

// SubjectNodeBackendList queries a worker node for its installed backends.
// Uses NATS request-reply.
func SubjectNodeBackendList(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.list"
}

// SubjectNodeBackendStop tells a worker node to stop its gRPC backend process.
// Equivalent to the local deleteProcess(). The node will:
// 1. Best-effort bounded Free() via gRPC (unless Force is true)
// 2. Kill the backend process
// 3. Can be restarted via another backend.start event.
//
// Request-reply, answered with a workerctl.BackendStopReply. A worker that predates that
// reply never answers, so the controller must treat a timeout as "unconfirmed"
// rather than "failed" — see RemoteUnloaderAdapter.stopBackend.
func SubjectNodeBackendStop(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.stop"
}

// SubjectNodeModelStop targets one supervisor process and acknowledges only
// after that process has exited and its worker-side resources are released.
func SubjectNodeModelStop(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".model.stop"
}

// SubjectNodeModelOp renews and completes the load operations a worker is
// watching. Request-reply, answered with a workerctl.OperationReply. A worker
// that predates it never answers, and the controller then treats the node as
// legacy.
func SubjectNodeModelOp(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".model.op"
}

// SubjectNodeBackendDelete tells a worker node to delete a backend (stop + remove files).
// Uses NATS request-reply.
func SubjectNodeBackendDelete(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.delete"
}

// SubjectNodeModelUnload tells a worker node to unload a model (gRPC Free) without killing the backend.
// Uses NATS request-reply.
func SubjectNodeModelUnload(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".model.unload"
}

// SubjectNodeModelPrefetch asks a worker node to download, place or drop the
// files of a model upgrade (workerctl.ModelPrefetchRequest).
func SubjectNodeModelPrefetch(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".model.prefetch"
}

// SubjectNodePromptCacheSync brings the disk prompt cache of a worker node up
// to date: the cluster settings and the purges it has not applied
// (workerctl.PromptCacheSyncRequest). Request-reply.
func SubjectNodePromptCacheSync(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".promptcache.sync"
}

// SubjectNodePromptCacheUsage asks a worker node what its disk prompt cache
// holds (workerctl.PromptCacheUsageReply). Request-reply.
func SubjectNodePromptCacheUsage(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".promptcache.usage"
}

// SubjectNodePromptCachePull asks a worker node to fetch cluster copies of
// disk prompt cache entries (workerctl.PromptCachePullRequest).
// Request-reply.
func SubjectNodePromptCachePull(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".promptcache.pull"
}

// SubjectNodeBackendPrevious acts on the previous build that a worker keeps of
// a backend (workerctl.BackendPreviousRequest). Request-reply.
func SubjectNodeBackendPrevious(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".backend.previous"
}

// SubjectNodeReclaimStatus asks a worker node for its storage reclaim state
// (workerctl.ReclaimStatusRequest). Request-reply.
func SubjectNodeReclaimStatus(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".reclaim.status"
}

// SubjectNodeReclaimRun asks a worker node to plan or run its storage reclaim
// (workerctl.ReclaimRunRequest). Request-reply.
func SubjectNodeReclaimRun(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".reclaim.run"
}

// SubjectNodeModelDelete tells a worker node to delete model files from disk.
// Uses NATS request-reply.
func SubjectNodeModelDelete(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".model.delete"
}

// SubjectNodeModelsRunning asks a worker node which model backend processes it
// currently has running. Uses NATS request-reply.
//
// This is the authoritative answer to "is this replica still alive". The worker
// owns the process table, so unlike a health probe against the backend's own
// serving port, its reply does not depend on whether that backend happens to be
// busy: a model mid-generation cannot answer a gRPC health check for minutes at
// a time, but the worker answers immediately either way.
func SubjectNodeModelsRunning(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".models.running"
}

// SubjectNodeStop tells a serve-backend node to shut down entirely
// (deregister + exit). The node will not restart the backend process.
func SubjectNodeStop(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".stop"
}

// File Staging (Request-Reply — targeted to specific nodes)
// These subjects use request-reply for synchronous file operations.

// SubjectNodeFilesEnsure tells a serve-backend node to download an S3 key to its local cache.
// Reply: workerctl.FileEnsureReply
func SubjectNodeFilesEnsure(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".files.ensure"
}

// SubjectNodeFilesStage tells a serve-backend node to upload a local file to S3.
// Reply: workerctl.FileStageReply
func SubjectNodeFilesStage(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".files.stage"
}

// SubjectNodeFilesRelease tells a serve-backend node to evict one request's ephemeral cache keys.
// Reply: workerctl.FileReleaseReply
func SubjectNodeFilesRelease(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".files.release"
}

// SubjectNodeFilesTemp tells a serve-backend node to allocate a temp file.
// Reply: workerctl.FileTempReply
func SubjectNodeFilesTemp(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".files.temp"
}

// SubjectNodeFilesListDir tells a serve-backend node to list files in a directory.
// Reply: workerctl.FileListDirReply
func SubjectNodeFilesListDir(nodeID string) string {
	return subjectNodePrefix + sanitizeSubjectToken(nodeID) + ".files.listdir"
}

// Cache Invalidation (Pub/Sub — broadcast to all instances)
const (
	// SubjectCacheInvalidateModels is broadcast by the replica that completed
	// a model install/delete. Peers subscribe and re-run
	// ModelConfigLoader.LoadModelConfigsFromPath so a chat completion routed
	// to a different replica can find the newly installed model.
	SubjectCacheInvalidateModels = "cache.invalidate.models"
	// SubjectCacheInvalidateBackends is broadcast after a backend
	// install/upgrade/delete. Peers retrigger their UpgradeChecker so the
	// 6-hour upgrade-available cache flips to fresh on every replica, not
	// just the one that handled the request.
	SubjectCacheInvalidateBackends = "cache.invalidate.backends"
	// SubjectCacheInvalidateP2PPeers is broadcast after a P2P device is paired
	// or revoked. A frontend with a P2P host has its own allowlist; the others
	// that run a host reload theirs from the shared store at once instead of at
	// the next periodic reload.
	SubjectCacheInvalidateP2PPeers = "cache.invalidate.p2ppeers"
	// SubjectPromptCacheStoreCheck asks every frontend to record which object
	// store it uses for the cluster copy of the prompt cache. The frontend
	// that turns the copy on broadcasts it (CacheInvalidateEvent), then reads
	// the answers from the database.
	SubjectPromptCacheStoreCheck = "cache.promptcache.storecheck"
	// SubjectP2POwnerChanged is broadcast (CacheInvalidateEvent, Op claimed
	// or released) when the frontend that runs a shared P2P identity
	// changes.
	SubjectP2POwnerChanged = "p2p.owner.changed"
)

// CacheInvalidateEvent is the payload for cache invalidation broadcasts.
// Element names a specific model/backend when known; empty means "the whole
// set was touched, do a full reload."
type CacheInvalidateEvent struct {
	Element        string `json:"element,omitempty"`
	Op             string `json:"op,omitempty"` // "install" | "delete" | "upgrade" | "rollback"
	ConfigRevision string `json:"config_revision,omitempty"`
}

// SubjectCacheInvalidateCollectionAll matches the collection cache
// invalidation subject of every collection.
const SubjectCacheInvalidateCollectionAll = "cache.invalidate.collections.*"

// SubjectCacheInvalidateCollection returns the NATS subject for collection cache invalidation.
func SubjectCacheInvalidateCollection(name string) string {
	return "cache.invalidate.collections." + sanitizeSubjectToken(name)
}

// SubjectSyncStateDelta returns the SyncedMap state sync subject (Pub/Sub — broadcast to all frontends).
//
// The reusable syncstate.SyncedMap component publishes a {op,key,value} delta on
// this subject whenever a replica mutates a piece of cross-replica in-memory
// state. Peers subscribe and apply the delta to their own map, so a round-robin
// API request that lands on a replica which did not originate the change still
// sees it. Convergence on (re)connect is done by re-hydrating from the durable
// source, so no request/reply snapshot subject is needed here.
func SubjectSyncStateDelta(name string) string {
	return subjectSyncStatePrefix + sanitizeSubjectToken(name) + ".delta"
}

const subjectSyncStatePrefix = "state."

// P2POwnerCallSubject is the request and reply subject on which a replica
// serves the P2P operations of the frontends that share its identity. It goes
// over the peer link only.
func P2POwnerCallSubject(instance string) string {
	return "p2p.owner.call." + sanitizeSubjectToken(instance)
}

// SubjectNodeTelemetry carries NodeTelemetryEvent: what one frontend observed
// about the worker nodes (their heartbeat readings and the requests it served on
// them), so that every frontend shows the same readings and history. It sits
// under the state root with the other state that the replicas share, which the
// recommended NATS permissions of the frontends already cover.
const SubjectNodeTelemetry = subjectSyncStatePrefix + "nodes.telemetry"

// SubjectNodeLive carries one second of output counters per frontend.
// It is separate from completed requests so it never feeds stored history.
const SubjectNodeLive = subjectSyncStatePrefix + "nodes.live"

// NodeTelemetryEvent is a batch of observations of one frontend.
type NodeTelemetryEvent struct {
	// Origin names the publishing process, which skips its own events: it has
	// already counted them.
	Origin string              `json:"origin"`
	Items  []NodeTelemetryItem `json:"items"`
}

// NodeTelemetryItem is one observation about one node. Exactly one of
// Heartbeat, Request and Removed is set.
type NodeTelemetryItem struct {
	NodeID string `json:"node_id"`
	// AgeMs is how long before publishing the observation was made. An age
	// instead of a time keeps the clocks of the frontends out of it.
	AgeMs     int64                   `json:"age_ms,omitempty"`
	Heartbeat *NodeTelemetryHeartbeat `json:"heartbeat,omitempty"`
	Request   *NodeTelemetryRequest   `json:"request,omitempty"`
	// Removed says that the node was deregistered.
	Removed bool `json:"removed,omitempty"`
}

// NodeTelemetryHeartbeat is what one heartbeat of a worker said. A nil field is
// unknown.
type NodeTelemetryHeartbeat struct {
	GPUUtilizationPercent *float64 `json:"gpu_utilization_percent,omitempty"`
	PowerWatts            *float64 `json:"power_watts,omitempty"`
	GPUTemperatureC       *float64 `json:"gpu_temperature_c,omitempty"`
	VRAMUsedPercent       *float64 `json:"vram_used_percent,omitempty"`
	RAMUsedPercent        *float64 `json:"ram_used_percent,omitempty"`
	// LoadPercent is the sample of the load history of the node.
	LoadPercent *float64 `json:"load_percent,omitempty"`
}

// NodeTelemetryRequest is the measurement of one finished request. Durations are
// in nanoseconds.
type NodeTelemetryRequest struct {
	Model            string        `json:"model"`
	CompletionTokens int           `json:"completion_tokens,omitempty"`
	GenDuration      time.Duration `json:"gen_ns,omitempty"`
	PromptTokens     int           `json:"prompt_tokens,omitempty"`
	PromptDuration   time.Duration `json:"prompt_ns,omitempty"`
	TTFT             time.Duration `json:"ttft_ns,omitempty"`
	// Untimed and Span: output with no generation timing over the last Span.
	Untimed bool          `json:"untimed,omitempty"`
	Span    time.Duration `json:"span_ns,omitempty"`
	// UntimedTokens are the generated tokens of an untimed request.
	UntimedTokens int `json:"untimed_tokens,omitempty"`
}

// Prefix-Cache Routing Sync (Pub/Sub - broadcast to all frontends)
//
// Frontends share prefix-cache observations so a request routed to any replica
// benefits from the prefix-affinity another replica already learned. This
// mirrors the OpCache live-sync pattern: plain NATS Core pub/sub, no JetStream.
const (
	SubjectPrefixCacheObserve    = "prefixcache.observe"
	SubjectPrefixCacheInvalidate = "prefixcache.invalidate"
	SubjectPrefixCachePressure   = "prefixcache.pressure"
	SubjectPrefixCacheResidency  = "prefixcache.residency"
)

// PrefixCacheOperation describes a backend-reported KV-cache residency change.
type PrefixCacheOperation string

const (
	PrefixCacheStore  PrefixCacheOperation = "store"
	PrefixCacheRemove PrefixCacheOperation = "remove"
	PrefixCacheClear  PrefixCacheOperation = "clear"
)

// PrefixCacheResidencyEvent reports exact backend KV-cache residency. Chain is
// the compatible shallow-to-deep prefix hash chain used by the router.
type PrefixCacheResidencyEvent struct {
	Operation PrefixCacheOperation `json:"operation"`
	Model     string               `json:"model"`
	NodeID    string               `json:"node_id"`
	Replica   int                  `json:"replica"`
	Chain     []uint64             `json:"chain,omitempty"`
}

// PrefixCacheObserveEvent announces that the replica (NodeID, Replica) served a
// request whose prefix chain ends at the given hashes for model. Chain is the
// full shallow-to-deep hash chain so peers can insert the same path. Affinity is
// per replica (a backend process with its own KV cache), not per node, so the
// replica index is carried so peers attribute the observation to the same one.
type PrefixCacheObserveEvent struct {
	Model   string   `json:"model"`
	Chain   []uint64 `json:"chain"`
	NodeID  string   `json:"node_id"`
	Replica int      `json:"replica"`
}

// PrefixCacheInvalidateEvent tells peers to drop entries for a replica. When
// Replica >= 0 it targets the single replica (Model, NodeID, Replica). When
// Replica < 0 it targets ALL replicas of (Model, NodeID), for example when a
// whole node goes offline.
type PrefixCacheInvalidateEvent struct {
	Model   string `json:"model"`
	NodeID  string `json:"node_id"`
	Replica int    `json:"replica"`
}

// PrefixCachePressureEvent announces one forced-disturb observed by a frontend.
// ID lets the publisher ignore its own NATS echo and all frontends ignore
// redelivery without inflating the autoscale signal.
type PrefixCachePressureEvent struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	Reset bool   `json:"reset,omitempty"`
}
