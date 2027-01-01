package nodes

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/LocalAI/pkg/vrambudget"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BackendNode represents a remote worker node.
// Workers are generic — they don't have a fixed backend type.
// The SmartRouter dynamically installs backends via NATS backend.install events.
type BackendNode struct {
	// WorkerIncarnation identifies the worker process that last reported. A new
	// value is proof that every load operation of the previous process ended.
	WorkerIncarnation string `gorm:"size:36" json:"worker_incarnation,omitempty"`
	ID                string `gorm:"primaryKey;size:36" json:"id"`
	Name              string `gorm:"uniqueIndex;size:255" json:"name"`
	NodeType          string `gorm:"size:32;default:backend" json:"node_type"`  // backend, agent
	Address           string `gorm:"size:255" json:"address"`                   // host:port for gRPC
	HTTPAddress       string `gorm:"size:255" json:"http_address"`              // host:port for HTTP file transfer
	Status            string `gorm:"size:32;default:registering" json:"status"` // registering, healthy, unhealthy, draining, pending
	// ApprovedAt is when the node was approved, by an admin or at its
	// registration, and nil for a node that waits for approval. It is the only
	// record of the approval: the status says whether the node is reachable.
	// See approval.go.
	ApprovedAt *time.Time `gorm:"index" json:"approved_at,omitempty"`
	TokenHash  string     `gorm:"size:64" json:"-"` // SHA-256 of registration token
	// TunnelTokenHash is the SHA-256 of the own credential of this node for the
	// tunnel: the token that it presents at GET /api/cluster/connect. It is not
	// the registration token. Registration mints a new random secret for each
	// node, returns it once and stores only this hash, so a registration token
	// that leaked does not open a tunnel for every node whose ID can be read.
	//
	// Empty means that no tunnel credential was minted for the node. A node that
	// registered before the column existed looks like this, and it cannot open a
	// tunnel until it registers again. The column cannot be filled in, because
	// the secret exists only in the response that minted it.
	TunnelTokenHash string `gorm:"size:64" json:"-"`
	// NodeTokenHash is the SHA-256 of the own credential of this node for the
	// self-service routes (heartbeat, drain, resume, deregister, its models, its
	// split report) and for registering again. Registration with a join token or
	// with the registration token mints it, returns the secret once and stores
	// only this hash. The registration token itself opens none of those routes.
	// Empty means that the node holds no credential yet: it registered before the
	// column existed, and it must register again.
	NodeTokenHash string `gorm:"size:64" json:"-"`
	// JoinTokenID names the join token that the node registered with, or is empty
	// for a node that registered another way. It is not a secret.
	JoinTokenID string `gorm:"size:32" json:"join_token_id,omitempty"`
	// JoinRoutes are the connections that the join token allowed (nats,
	// websocket), comma separated. Empty means any. A registration of the node
	// with its own credential may ask for those routes only.
	JoinRoutes    string `gorm:"size:64" json:"join_routes,omitempty"`
	TotalVRAM     uint64 `gorm:"column:total_vram" json:"total_vram"`         // Total GPU VRAM in bytes
	AvailableVRAM uint64 `gorm:"column:available_vram" json:"available_vram"` // Available GPU VRAM in bytes
	// ReservedVRAM is a soft, in-tick reservation deducted by the scheduler when
	// it picks this node to load a model. Workers reset it back to 0 on each
	// heartbeat (the worker is the source of truth for actual free VRAM); the
	// reservation is only here to keep two scheduling decisions within the
	// same heartbeat window from over-committing the same node.
	ReservedVRAM    uint64  `gorm:"column:reserved_vram;default:0" json:"reserved_vram"`
	TotalRAM        uint64  `gorm:"column:total_ram" json:"total_ram"`         // Total system RAM in bytes (fallback when no GPU)
	AvailableRAM    uint64  `gorm:"column:available_ram" json:"available_ram"` // Available system RAM in bytes
	CPULogicalCores uint64  `gorm:"column:cpu_logical_cores;default:0" json:"cpu_logical_cores"`
	CPUUsagePercent float64 `gorm:"column:cpu_usage_percent;default:0" json:"cpu_usage_percent"`
	CPULoad1        float64 `gorm:"column:cpu_load_1;default:0" json:"cpu_load_1"`

	// DefaultThreads is the thread count the worker would use for a model
	// that sets none: its physical cores, capped by its CPU limit. 0 for a
	// worker that does not report it.
	DefaultThreads int `gorm:"column:default_threads;default:0" json:"default_threads,omitempty"`
	// TotalDisk / AvailableDisk describe the filesystem that BACKS THE WORKER'S
	// MODELS DIRECTORY, not the root filesystem: staged weights are written
	// there, so that is the only mount whose free space decides whether a
	// staging request can succeed. Reported by the worker on registration and
	// refreshed on every heartbeat.
	//
	// TotalDisk == 0 means "this worker does not report disk" (pre-upgrade
	// worker, or a stat that failed) and is the ONLY value readers may treat as
	// unknown. AvailableDisk == 0 is a real, actionable reading: it is exactly
	// what a 100%-full node reports, and the case this pair exists to catch.
	TotalDisk     uint64 `gorm:"column:total_disk;default:0" json:"total_disk"`
	AvailableDisk uint64 `gorm:"column:available_disk;default:0" json:"available_disk"`
	// ReclaimableDisk is what the storage reclaim of the worker could free by
	// deleting staged models that nothing uses. 0 when the worker has the
	// category off.
	ReclaimableDisk uint64 `gorm:"column:reclaimable_disk;default:0" json:"reclaimable_disk,omitempty"`
	GPUVendor       string `gorm:"column:gpu_vendor;size:32" json:"gpu_vendor"` // nvidia, amd, intel, vulkan, unknown
	// ReclaimProtocol is workerctl.ReclaimProtocol of a worker that writes
	// presence files and serves the reclaim verbs; 0 for an older one. Read it
	// with reclaimProtocolOf: the claim expires.
	ReclaimProtocol int `gorm:"column:reclaim_protocol;default:0" json:"reclaim_protocol,omitempty"`
	// ReclaimProtocolAt is when a registration or a heartbeat last made the
	// claim.
	ReclaimProtocolAt *time.Time `gorm:"column:reclaim_protocol_at" json:"-"`
	// ReclaimOverride is the storage reclaim override of an admin, as JSON.
	// A registration keeps it.
	ReclaimOverride string `gorm:"column:reclaim_override;type:text" json:"-"`
	// GPUComputeCapability is the worker GPU's compute capability as
	// "major.minor" (e.g. "12.1" for GB10 / DGX Spark). Reported by the worker
	// on registration; used by the router to pick per-arch options (e.g. a
	// larger physical batch on Blackwell). Empty when unknown / non-NVIDIA.
	GPUComputeCapability string `gorm:"column:gpu_compute_capability;size:16" json:"gpu_compute_capability"`
	// Capability is the worker's own meta-backend capability string (e.g.
	// "nvidia-cuda-13", "metal", "default"), reported at registration. The
	// controller cannot derive it: OS-dependent capabilities (metal,
	// darwin-x86, nvidia-l4t) and the CUDA-runtime refinements are only
	// visible on the worker itself. Empty for workers registered before this
	// field existed; readers fall back to system.CapabilityFromGPU.
	Capability string `gorm:"column:capability;size:64" json:"capability,omitempty"`
	// MaxReplicasPerModel caps how many replicas of any one model can run on
	// this node concurrently. Default 1 preserves the historical "one
	// (node, model)" assumption; set higher (via worker --max-replicas-per-model)
	// to allow stacking replicas on a fat node.
	MaxReplicasPerModel int `gorm:"column:max_replicas_per_model;default:1" json:"max_replicas_per_model"`
	// Weight is the operator-set relative weight of this node (worker
	// LOCALAI_NODE_WEIGHT, default 100). It is the node priority: a heavier node
	// is preferred on a cold pick and carries proportionally more in-flight work
	// (in_flight/weight is minimised). A strong prefix-cache hit still wins over
	// it, and equal weights reproduce the plain least-in-flight order. Unrelated
	// to the carrier weight of carrier_rank.go. Always >= 1.
	Weight int `gorm:"column:weight;default:100" json:"node_weight"`
	// WeightManuallySet marks Weight as an admin override set from the UI or
	// API, which a worker re-registration does not overwrite (see
	// MaxReplicasPerModelManuallySet). Cleared by ResetNodeWeight.
	WeightManuallySet bool `gorm:"column:weight_manually_set;default:false" json:"node_weight_manually_set"`
	// MaxReplicasPerModelManuallySet flags the value above as a UI-set
	// admin override. When true, the worker's CLI value is ignored on
	// re-registration so the override survives worker restarts. Cleared
	// by an explicit "reset to worker default" action.
	MaxReplicasPerModelManuallySet bool `gorm:"column:max_replicas_per_model_manually_set;default:false" json:"max_replicas_per_model_manually_set"`
	// VRAMBudget is the operator-set allocation cap for this node ("80%" or
	// "12GB"; empty = no cap). VRAMBudgetBytes is that budget resolved to an
	// absolute ceiling against the node's raw TotalVRAM (0 = none) and is the
	// value actually enforced: available_vram is written as min(reported,
	// ceiling) so the SQL scheduler places against budgeted capacity. TotalVRAM
	// stays raw so a percentage budget can be recomputed if capacity changes.
	VRAMBudget      string `gorm:"column:vram_budget;size:32" json:"vram_budget,omitempty"`
	VRAMBudgetBytes uint64 `gorm:"column:vram_budget_bytes;default:0" json:"vram_budget_bytes,omitempty"`
	// VRAMBudgetManuallySet marks the budget as a UI-set admin override so the
	// worker's re-registration value does not clobber it (mirrors
	// MaxReplicasPerModelManuallySet).
	VRAMBudgetManuallySet bool `gorm:"column:vram_budget_manually_set;default:false" json:"vram_budget_manually_set"`
	// LimitsWorker are the memory settings the worker's env set (NodeLimits
	// as JSON), stored at registration. LimitsOverride are the ones an admin
	// set for this node, sticky across worker restarts. See node_limits.go.
	LimitsWorker   string `gorm:"column:limits_worker;type:text" json:"limits_worker,omitempty"`
	LimitsOverride string `gorm:"column:limits_override;type:text" json:"limits_override,omitempty"`
	// UnifiedMemory is reported by a worker whose GPU shares the system
	// memory (for example a GB10 or Apple silicon).
	UnifiedMemory bool `gorm:"column:unified_memory;default:false" json:"unified_memory,omitempty"`
	// HeadroomVRAM is the GPU memory the memory reclaimer of this node keeps
	// free when a model is placed: (1 - threshold) of its memory while the
	// reclaimer is on, else 0. Refreshed on each heartbeat; the placement
	// queries subtract it from the free VRAM.
	HeadroomVRAM uint64 `gorm:"column:headroom_vram;default:0" json:"headroom_vram,omitempty"`
	// Version is the LocalAI build version reported by the worker at
	// registration. Empty for workers registered before this field existed.
	Version string `gorm:"column:version;size:64" json:"version,omitempty"`
	// Commit is the git commit hash the worker binary was built from.
	Commit string `gorm:"column:commit;size:64" json:"commit,omitempty"`
	// Attached lists the routes ("nats", "tunnel") that the worker reported it
	// holds and is connected on, separated by commas. nodes.RoutesOf reads it.
	Attached string `gorm:"column:attached;size:64" json:"attached,omitempty"`
	// Follow lists the routes the operator gave the worker, separated by commas,
	// and FollowError is why some of them are not held, in the words of the
	// worker. A node that never sent a heartbeat has neither.
	Follow      string `gorm:"column:follow;size:64" json:"follow,omitempty"`
	FollowError string `gorm:"column:follow_error;size:255" json:"follow_error,omitempty"`
	// SplitServer is set when the node is a split server: it may serve
	// model-split workers (llama.cpp RPC and MLX helpers). A worker becomes
	// one only by a choice of its operator (the worker's --split-server flag,
	// sent at registration) or of the admin (the Nodes page, REST or MCP).
	// Only a split server runs the P2P host for split workers, accepts them
	// and is admitted on the relays for them.
	SplitServer bool `gorm:"column:split_server;default:false" json:"split_server"`
	// SplitServerManuallySet marks SplitServer as the admin's choice, which a
	// re-registration does not overwrite (see MaxReplicasPerModelManuallySet).
	SplitServerManuallySet bool `gorm:"column:split_server_manually_set;default:false" json:"split_server_manually_set,omitempty"`
	// PeerID is the P2P peer ID of a worker that joined with a worker invite.
	// The node is pinned to it: registration, the node routes and the tunnel
	// accept such a node only from that peer, over P2P. Empty for a node that
	// registers with the registration token.
	PeerID string `gorm:"column:peer_id;size:64;index" json:"peer_id,omitempty"`
	// TunnelTransport is how the tunnel of the worker reaches a frontend, as
	// the worker reported it: "websocket" or "p2p". Empty when the worker holds
	// no tunnel or does not report it. TunnelPath is the path of a P2P tunnel
	// (direct, hole_punched or relayed), and TunnelLimited says that the relay
	// of that path limits its data or its time.
	TunnelTransport string    `gorm:"column:tunnel_transport;size:16" json:"tunnel_transport,omitempty"`
	TunnelPath      string    `gorm:"column:tunnel_path;size:16" json:"tunnel_path,omitempty"`
	TunnelLimited   bool      `gorm:"column:tunnel_limited;default:false" json:"tunnel_limited,omitempty"`
	APIKeyID        string    `gorm:"size:36" json:"-"` // auto-provisioned API key ID (for cleanup)
	AuthUserID      string    `gorm:"size:36" json:"-"` // auto-provisioned user ID (for cleanup)
	LastHeartbeat   time.Time `gorm:"column:last_heartbeat" json:"last_heartbeat"`
	// DrainDeadline is set while the node drains: the time at which the
	// replicas still on it are removed even if no replacement is loaded yet.
	// Nil when the node does not drain, or drains at once (see DrainNode).
	DrainDeadline *time.Time `gorm:"column:drain_deadline" json:"drain_deadline,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const (
	NodeTypeBackend = "backend"
	NodeTypeAgent   = "agent"

	StatusHealthy   = "healthy"
	StatusPending   = "pending"
	StatusOffline   = "offline"
	StatusDraining  = "draining"
	StatusUnhealthy = "unhealthy"

	// Column names (must match gorm:"column:" tags on BackendNode)
	ColAvailableVRAM       = "available_vram"
	ColTotalVRAM           = "total_vram"
	ColReservedVRAM        = "reserved_vram"
	ColAvailableRAM        = "available_ram"
	ColCPULogicalCores     = "cpu_logical_cores"
	ColCPUUsagePercent     = "cpu_usage_percent"
	ColCPULoad1            = "cpu_load_1"
	ColTotalDisk           = "total_disk"
	ColAvailableDisk       = "available_disk"
	ColReclaimableDisk     = "reclaimable_disk"
	ColGPUVendor           = "gpu_vendor"
	ColGPUComputeCap       = "gpu_compute_capability"
	ColLastHeartbeat       = "last_heartbeat"
	ColMaxReplicasPerModel = "max_replicas_per_model"
	ColVRAMBudget          = "vram_budget"
	ColVRAMBudgetBytes     = "vram_budget_bytes"
	ColLimitsWorker        = "limits_worker"
	ColLimitsOverride      = "limits_override"
	ColHeadroomVRAM        = "headroom_vram"
)

var (
	// ErrNodeNotFound reports that a lifecycle transition targeted a missing node.
	ErrNodeNotFound = gorm.ErrRecordNotFound
	// ErrNodeStatusConflict reports that a node exists but no longer has the
	// status required by a conditional lifecycle transition.
	ErrNodeStatusConflict = errors.New("node status conflict")
	// ErrNodePinned reports a registration under the name of a node that
	// belongs to another P2P peer, or that belongs to the registration token
	// while the caller is a P2P worker (or the other way round).
	ErrNodePinned = errors.New("the node name belongs to another worker")
)

// NodeModel tracks which models are loaded on which nodes.
//
// Multiple replicas of the same model on the same node are allowed; each
// replica has its own ReplicaIndex (0..MaxReplicasPerModel-1), its own
// gRPC Address (each replica is a separate worker process on its own port),
// and its own InFlight counter.
type NodeModel struct {
	ID           string `gorm:"primaryKey;size:36" json:"id"`
	NodeID       string `gorm:"index;size:36" json:"node_id"`
	ModelName    string `gorm:"index;size:255" json:"model_name"`
	ReplicaIndex int    `gorm:"column:replica_index;default:0;index" json:"replica_index"`
	Address      string `gorm:"size:255" json:"address"`           // gRPC address for this replica's backend process
	State        string `gorm:"size:32;default:idle" json:"state"` // staging, loading, loaded, unloading, idle
	InFlight     int    `json:"in_flight"`                         // number of active requests on this replica
	// Live covers all replicas of the same model on this node.
	Live *hosttelemetry.LivePoint `gorm:"-" json:"live,omitempty"`
	// UnloadReason tells the worker why UnloadReplica unloads this row. It is
	// not stored.
	UnloadReason model.StopReason `gorm:"-" json:"-"`
	// TokensPerSecond is the generation rate of the model on this node over
	// the last 10 s. It is not stored. Absent when the model did not generate.
	TokensPerSecond *float64 `gorm:"-" json:"tokens_per_second,omitempty"`
	// TTFTP50Ms is the median time to first token of the model on this node
	// over the last 5 min. It is not stored. Absent when no request gave one.
	TTFTP50Ms            *float64   `gorm:"-" json:"ttft_p50_ms,omitempty"`
	LastUsed             time.Time  `json:"last_used"`
	LoadingBy            string     `gorm:"size:36" json:"loading_by,omitempty"`    // frontend ID that triggered loading
	BackendType          string     `gorm:"size:128" json:"backend_type,omitempty"` // e.g. "llama-cpp"; used by reconciler to replicate loads
	ModelOptsBlob        []byte     `gorm:"type:bytea" json:"-"`                    // serialized pb.ModelOptions for replica scale-ups
	ConfigRevision       string     `gorm:"column:config_revision;size:255" json:"config_revision,omitempty"`
	EffectiveOptionsHash string     `gorm:"column:effective_options_hash;size:128" json:"effective_options_hash,omitempty"`
	CleanupError         string     `gorm:"column:cleanup_error;type:text" json:"cleanup_error,omitempty"`
	CleanupAttempts      int        `gorm:"column:cleanup_attempts;default:0" json:"cleanup_attempts,omitempty"`
	CleanupNextRetryAt   *time.Time `gorm:"column:cleanup_next_retry_at" json:"cleanup_next_retry_at,omitempty"`
	// LoadGeneration names the load attempt that created this replica row. A row
	// still staging or loading whose attempt no longer has a job is abandoned.
	LoadGeneration string `gorm:"column:load_generation;size:36;not null;default:''" json:"-"`
	// SizeBytes is the memory estimate the replica was placed with, for the
	// largest-first eviction order (size_aware_eviction). 0 when unknown.
	SizeBytes uint64 `gorm:"column:size_bytes;default:0" json:"size_bytes,omitempty"`
	// MemoryFit is what the backend's memory fit decided for this replica's
	// load (the "memory_fit" object of the LoadModel result, JSON). Empty
	// when the backend sent none. Written once the replica is loaded.
	MemoryFit json.RawMessage `gorm:"column:memory_fit;type:bytea" json:"memory_fit,omitempty" swaggertype:"object"`
	// EngineDefaults is the "engine_defaults" object of the same load: the
	// devices and what each llama.cpp patch switch does on them.
	EngineDefaults json.RawMessage `gorm:"column:engine_defaults;type:bytea" json:"engine_defaults,omitempty" swaggertype:"object"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// ModelLoadInfo is per-model load metadata kept independently of NodeModel rows
// so the Replica Reconciler can re-load a model after every replica row has
// been removed (worker death, eviction, MarkOffline reaping, frontend restart
// with stale heartbeats).
//
// Why a separate table when the same blob is also stamped on each NodeModel
// row? NodeModel rows are tied to a live (node, replica) slot and get deleted
// when a backend stops being healthy. Tying the only copy of load info to
// that lifecycle is exactly what caused Bug-1: a frontend restart followed by
// transient worker-row removal left no copy of ModelOptions, so the reconciler
// could not bring `min_replicas` back without a fresh inference request.
//
// Keyed by ModelName (the tracking key used by the router); last-write-wins
// on the opts blob because two concurrent frontends dispatching the same
// model with slightly different opts converge on whichever finished last.
// That is identical to the per-NodeModel-row semantics today; if a stronger
// guarantee is needed in the future, the row carries UpdatedAt for ordering.
type ModelLoadInfo struct {
	ModelName      string    `gorm:"primaryKey;size:255" json:"model_name"`
	BackendType    string    `gorm:"size:128" json:"backend_type"`
	ModelOptsBlob  []byte    `gorm:"type:bytea" json:"-"`
	ConfigRevision string    `gorm:"column:config_revision;size:255" json:"config_revision,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ModelConfigState is the controller's current configuration generation for a model.
type ModelConfigState struct {
	ModelName      string    `gorm:"primaryKey;size:255" json:"model_name"`
	ConfigRevision string    `gorm:"column:config_revision;size:255;check:model_config_states_revision_nonempty,config_revision <> ''" json:"config_revision"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

var ErrStaleModelConfigRevision = errors.New("stale model config revision")

// NodeLabel is a key-value label on a node (like K8s labels).
type NodeLabel struct {
	ID     string `gorm:"primaryKey;size:36" json:"id"`
	NodeID string `gorm:"uniqueIndex:idx_node_label;size:36" json:"node_id"`
	Key    string `gorm:"uniqueIndex:idx_node_label;size:128" json:"key"`
	Value  string `gorm:"size:255" json:"value"`
}

// ModelSchedulingConfig defines how a model should be scheduled across the cluster.
// All fields are optional:
//   - NodeSelector only → constrain nodes, single replica
//   - MinReplicas/MaxReplicas only → auto-scale on any node
//   - Both → auto-scale on matching nodes
//   - Neither → no-op (default behavior)
//
// Auto-scaling is enabled when MinReplicas > 0, MaxReplicas > 0, or SpreadAll is set.
type ModelSchedulingConfig struct {
	ID           string `gorm:"primaryKey;size:36" json:"id"`
	ModelName    string `gorm:"uniqueIndex;size:255" json:"model_name"`
	NodeSelector string `gorm:"type:text" json:"node_selector,omitempty"` // JSON {"key":"value",...}
	MinReplicas  int    `gorm:"default:0" json:"min_replicas"`
	MaxReplicas  int    `gorm:"default:0" json:"max_replicas"`
	// SpreadAll requests one replica on every node matching NodeSelector
	// (every healthy backend node when the selector is empty), tracked as
	// nodes join and leave. Mutually exclusive with MinReplicas/MaxReplicas.
	// The reconciler turns this into a dynamic Min==Max target each tick.
	SpreadAll bool `gorm:"column:spread_all;default:false" json:"spread_all,omitempty"`
	// Prefix-cache-aware routing (epic #10063). RoutePolicy "" means inherit
	// the cluster-wide default. Thresholds are per-model overrides; 0 means
	// inherit the global default.
	RoutePolicy         string             `gorm:"column:route_policy;size:32" json:"route_policy,omitempty"`
	BalanceAbsThreshold int                `gorm:"column:balance_abs_threshold;default:0" json:"balance_abs_threshold,omitempty"`
	BalanceRelThreshold float64            `gorm:"column:balance_rel_threshold;default:0" json:"balance_rel_threshold,omitempty"`
	MinPrefixMatch      float64            `gorm:"column:min_prefix_match;default:0" json:"min_prefix_match,omitempty"`
	ScorerWeights       map[string]float64 `gorm:"column:routing_scorer_weights;serializer:json" json:"scorer_weights,omitempty"`
	// UpgradeStrategy is how an upgrade of the model replaces its running
	// replicas (UpgradeStrategyStopAndStart, UpgradeStrategyCanary). Empty
	// means stop and start.
	UpgradeStrategy string `gorm:"column:upgrade_strategy;size:32" json:"upgrade_strategy,omitempty"`
	// UnsatisfiableUntil is set by the reconciler when no candidate node has
	// free capacity for this model; while in the future, the reconciler skips
	// scale-up attempts for this model. Cleared on cluster events that could
	// change capacity (new node registers, node approved, labels change,
	// max-replicas-per-model changes) or when the cooldown expires.
	UnsatisfiableUntil *time.Time `gorm:"column:unsatisfiable_until" json:"unsatisfiable_until,omitempty"`
	// UnsatisfiableTicks is hysteresis: incremented each tick capacity==0,
	// promoted to UnsatisfiableUntil once it crosses a small threshold to
	// avoid one-tick flaps. Reset on any successful scale-up.
	UnsatisfiableTicks int       `gorm:"column:unsatisfiable_ticks;default:0" json:"unsatisfiable_ticks"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`

	// TargetModel is the model this rule actually governs: ModelName itself,
	// or, when ModelName is an alias, the model that alias points at. Callers
	// must use Target() for anything that touches a loaded replica (counting,
	// capacity, scheduling, eviction) and ModelName for anything that touches
	// this rule's own row.
	//
	// Every read re-derives it from the live alias mapping, so Go callers never
	// see a stale value. It is stored as well, purely so the eviction guard in
	// evictLRUAndFreeNodeFrom can match a rule to a loaded replica inside its
	// locking transaction: that check is raw SQL and cannot resolve an alias.
	// RefreshSchedulingTargets rewrites the stored copy on every reconciler
	// tick, so repointing an alias reaches the guard within a tick.
	TargetModel string `gorm:"column:target_model;size:255" json:"target_model,omitempty"`
	// ModelIsAlias reports whether ModelName is an alias rather than a model.
	// Also derived on every read. An alias whose TargetModel equals ModelName
	// is one that could not be resolved (its target is gone, or points at
	// another alias): it governs nothing loadable.
	ModelIsAlias bool `gorm:"-" json:"model_is_alias,omitempty"`
	// Shadowed reports that another rule already governs this rule's target, so
	// this one has no effect. Set only by ListModelSchedulings, which sees every
	// rule at once. Write paths reject creating such a pair, but one can still
	// arrive from a seed file or from repointing an alias onto a model that
	// already has a rule, and an inert rule the operator cannot see is worse
	// than one that is labelled.
	Shadowed bool `gorm:"-" json:"shadowed,omitempty"`
}

// The upgrade strategies of a model in a cluster.
const (
	// UpgradeStrategyStopAndStart stops every replica, switches the files and
	// the config, and loads the new version as the load check. It is the
	// default, and the only strategy a standalone server has.
	UpgradeStrategyStopAndStart = "stop_and_start"
	// UpgradeStrategyCanary loads one replica of the new version next to the
	// old ones and replaces the others after its check. It is accepted and
	// stored, but not available yet: an upgrade stops and starts.
	UpgradeStrategyCanary = "canary"
)

// ValidUpgradeStrategy reports whether s is a strategy a rule may store. The
// empty string means the default.
func ValidUpgradeStrategy(s string) bool {
	switch s {
	case "", UpgradeStrategyStopAndStart, UpgradeStrategyCanary:
		return true
	}
	return false
}

// EffectiveUpgradeStrategy is the strategy the rule asks for, with the
// default for an empty value.
func (c ModelSchedulingConfig) EffectiveUpgradeStrategy() string {
	if c.UpgradeStrategy == "" {
		return UpgradeStrategyStopAndStart
	}
	return c.UpgradeStrategy
}

// Target returns the model this rule governs. It falls back to ModelName when
// the rule was built by hand rather than read through the registry, so a rule
// that was never alias-resolved still governs itself.
func (c ModelSchedulingConfig) Target() string {
	if c.TargetModel != "" {
		return c.TargetModel
	}
	return c.ModelName
}

// NodeWithExtras extends BackendNode with computed fields for list views.
type NodeWithExtras struct {
	BackendNode
	ModelCount    int               `json:"model_count"`
	InFlightCount int               `json:"in_flight_count"`
	Labels        map[string]string `json:"labels,omitempty"`
	// LoadHistory holds the node's recent load readings in percent, oldest
	// first: VRAM use on a node with a GPU, CPU use otherwise. It lives in
	// memory only and is absent for a worker that has not reported yet.
	LoadHistory []float64 `json:"load_history,omitempty"`
	// Telemetry is the live throughput, latency and GPU reading of the node.
	// The frontend merges live counters in memory only.
	Telemetry *hosttelemetry.Telemetry `json:"telemetry,omitempty"`
	// RouteState says, for each route of the node (the heartbeat, NATS, the
	// tunnel), if it is live: what the health monitor judges the node by. The
	// registry does not fill it; the node endpoints do, in distributed mode.
	RouteState []RouteState `json:"route_state,omitempty"`
	// LeavingReplicas is, on a draining node, the number of loaded replicas
	// still on it: they serve until a replacement loads elsewhere, the model no
	// longer needs them, or the drain deadline passes. Zero on any other node.
	LeavingReplicas int `json:"leaving_replicas,omitempty"`
	// MemoryEviction is whether the scheduler may unload idle models on the
	// node for a model with an advisory size estimate, and where that value
	// comes from (see NodePolicy).
	MemoryEviction NodeMemoryEviction `json:"distributed_memory_eviction"`
	// SplitCapacity is the usable memory of the model-split workers attached
	// to this node, per engine, with the local and combined capacities it
	// gives. It is transient and absent when no usable worker is attached.
	SplitCapacity []NodeSplitCapacity `json:"split_capacity,omitempty"`
}

// NodeMemoryEviction is the distributed_memory_eviction value in force on a
// node: one value, and its source (override, worker or cluster).
type NodeMemoryEviction struct {
	Allowed bool   `json:"allowed"`
	Source  string `json:"source"`
}

// memoryEvictionOf is the NodeMemoryEviction of n.
func (r *NodeRegistry) memoryEvictionOf(n *BackendNode) NodeMemoryEviction {
	p := r.NodePolicy(n)
	return NodeMemoryEviction{Allowed: p.DistributedMemoryEviction, Source: p.Sources["distributed_memory_eviction"]}
}

// leavingReplicas is the LeavingReplicas of a node with loaded replicas.
func leavingReplicas(status string, loaded int) int {
	if status == StatusDraining {
		return loaded
	}
	return 0
}

// PendingBackendOp is a durable intent for a backend lifecycle operation
// (delete/install/upgrade) that needs to eventually apply on a specific node.
//
// Without this table, a backend delete against an offline node silently
// dropped: the frontend skipped the node, the node came back later with the
// backend still installed, and the operator saw a zombie. Now the intent is
// recorded regardless of node status; the state reconciler drains the queue
// whenever a node is healthy and removes the row on success. Reissuing the
// same operation while a row exists updates NextRetryAt instead of stacking
// duplicates (see the unique index).
type PendingBackendOp struct {
	ID          uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	NodeID      string    `gorm:"index;size:36;not null;uniqueIndex:idx_pending_backend_op,priority:1" json:"node_id"`
	Backend     string    `gorm:"index;size:255;not null;uniqueIndex:idx_pending_backend_op,priority:2" json:"backend"`
	Op          string    `gorm:"size:16;not null;uniqueIndex:idx_pending_backend_op,priority:3" json:"op"`
	Galleries   []byte    `gorm:"type:bytea" json:"-"` // serialized JSON for install/upgrade retries
	Attempts    int       `gorm:"default:0" json:"attempts"`
	LastError   string    `gorm:"type:text" json:"last_error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	NextRetryAt time.Time `gorm:"index" json:"next_retry_at"`
}

// ModelLoadJob is one in-flight cold load of a model. Exactly one row per
// trackingKey may be active at a time; that uniqueness — not the lifetime of an
// advisory lock — is what de-duplicates concurrent loaders across replicas.
//
// Before this table the whole cold load (backend install, multi-GB staging,
// checkpoint load) ran inside the per-model advisory lock, so every other
// replica's request for the model blocked on pg_advisory_lock for tens of
// minutes and was killed by the role's statement_timeout. The job row lets the
// lock shrink to the claim while the work itself runs unlocked and observable.
//
// Terminal rows are deleted rather than retained: NodeModel is already the
// record of what is loaded, and keeping finished jobs would create a second
// source of truth about it.
type ModelLoadJob struct {
	// A job is keyed by the model and the node it loads on, so a slow load on
	// one node never blocks a load of the same model on another node. A row
	// with an empty NodeID was written before the node was chosen first (an
	// older binary), and is treated as a load on an unknown node.
	TrackingKey string `gorm:"primaryKey;size:255" json:"tracking_key"`
	NodeID      string `gorm:"primaryKey;size:36;not null;default:''" json:"node_id"`
	// Generation names one attempt to load the model. It is immutable for the
	// life of the row, and every write of the row is conditional on it, so an
	// owner that lost the job cannot change its successor. The empty string
	// marks a row an older binary wrote; see backfillLoadJobGenerations.
	Generation   string `gorm:"size:36;not null;default:''" json:"-"`
	State        string `gorm:"size:16;not null;index" json:"state"`
	OwnerReplica string `gorm:"size:64" json:"owner_replica"`
	NodeName     string `gorm:"size:255" json:"node_name"`
	ReplicaIndex int    `json:"replica_index"`
	BytesSent    int64  `json:"bytes_sent"`
	TotalBytes   int64  `json:"total_bytes"`
	FileIndex    int    `json:"file_index"`
	TotalFiles   int    `json:"total_files"`
	LastError    string `gorm:"type:text" json:"last_error,omitempty"`
	// StartedAt is when the job first reported bytes, and is what the ETA rate
	// is measured from. Distinct from CreatedAt, which also covers node
	// selection and backend install — phases that move no bytes and would skew
	// the derived rate low.
	StartedAt time.Time `json:"started_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// LastProgress is a heartbeat, not a byte counter: the runner touches it on
	// a fixed interval for as long as it is alive, whether or not bytes are
	// moving. A checkpoint load legitimately transfers zero bytes for many
	// minutes, so a reaper keyed on byte movement would reclaim a healthy job
	// mid-load. Byte progress is measured separately, by load_deadline.go.
	LastProgress time.Time `gorm:"index" json:"last_progress_at"`
	// ProgressAt is when the load last moved forward: a new phase, a new file
	// or more bytes. Unlike LastProgress it does not move while a load sits
	// still, so a request can tell a stalled load from a slow one. Nil on rows
	// an older binary wrote; CreatedAt stands in for it.
	ProgressAt *time.Time `json:"progress_at,omitempty"`
	// LeaseUntil is the owner's lease, in database time. The owner pushes it
	// forward with every heartbeat. A running job whose lease is missing or in
	// the past has no live owner.
	LeaseUntil *time.Time `json:"-"`
	// PhaseStartedAt is when the running phase (State) started. Each phase has
	// its own budget and its clock restarts on every transition. Nil on rows an
	// older binary wrote.
	PhaseStartedAt *time.Time `json:"phase_started_at,omitempty"`
	// PhaseBudgetSeconds is how long the running phase may go without
	// progress before the load fails. Zero when unknown.
	PhaseBudgetSeconds int64 `gorm:"not null;default:0" json:"phase_budget_seconds,omitempty"`
	// WeightsRead is the worker's hint that the backend read its weights from
	// storage and stopped reading: it is initializing. Informational only; it
	// never extends a deadline.
	WeightsRead bool `gorm:"not null;default:false" json:"weights_read,omitempty"`
	// LoadProgress is the backend's own load progress in percent, for a
	// backend that reports it (the LoadProgress RPC). Nil when it reports
	// none. An advance extends the loading phase.
	LoadProgress *float64 `json:"load_progress,omitempty"`
	// LegacyWorker is true when the load runs on a worker that cannot name
	// operations. Its stop is by exact address, and its hold is the load
	// deadline.
	LegacyWorker bool `gorm:"not null;default:false" json:"-"`
	// OpConfirmed is true once the remote work of a failed job is known to have
	// ended: the owner saw the backend answer, the worker acknowledged a stop, or
	// the worker restarted. It shortens the stop window.
	OpConfirmed bool `gorm:"not null;default:false" json:"-"`
	// CancelRequested marks a job an administrator cancelled.
	CancelRequested bool `gorm:"not null;default:false" json:"-"`
	// StopDeadline is set when the job fails: the earliest moment the model may
	// be loaded again. It is database time too.
	StopDeadline *time.Time `json:"-"`
}

// Op constants mirror the operation names used by DistributedBackendManager
// so callers don't repeat stringly-typed values.
const (
	OpBackendDelete  = "delete"
	OpBackendInstall = "install"
	OpBackendUpgrade = "upgrade"
)

// NodeRegistry manages backend node registration and lookup in PostgreSQL.
type NodeRegistry struct {
	db *gorm.DB
	// weightSource and ranks break ties between equally fit nodes by the carrier
	// that reaches them (see carrier_rank.go). weightSource is nil until
	// SetCarrierWeights.
	weightSource atomic.Pointer[CarrierWeightSource]
	ranks        rankCache
	// clock stamps display fields of load jobs. Tests replace it to prove that
	// the lease never depends on it. nil means time.Now.
	clock func() time.Time
	// leaseTTL overrides loadJobLeaseTTL when set (tests).
	leaseTTL time.Duration
	// backendOpLocks keeps live backend operations and the reconciler off the
	// same (node, backend) at the same time.
	backendOpLocks backendOpLocks
	// incarnations caches the last worker incarnation seen per node.
	incarnations sync.Map
	// replicaRemovedHooks are invoked after a replica row for (modelName, nodeID)
	// is removed. This is the single chokepoint that lets dependent state be
	// invalidated no matter which removal path (router eviction, reconciler
	// scale-down, probe reaper, health-monitor reap, RemoteUnloaderAdapter) ran.
	// The replicaIndex argument is the SPECIFIC replica removed, or negative to
	// signal "all replicas of (modelName, nodeID)".
	//
	// A LIST, not a single slot: the prefix-cache index and the frontend's local
	// model store are independent subsystems that both need invalidating, and
	// they are wired from different places. With one slot the second registration
	// silently displaced the first.
	//
	// Stored in an atomic.Pointer to an immutable slice so the startup wiring
	// (append) and request / reconcile handling (fire) are race-free.
	replicaRemovedHooks atomic.Pointer[[]func(modelName, nodeID string, replicaIndex int)]

	// newHolderHook is set at startup, see SetNewHolderHook.
	newHolderHook atomic.Pointer[func(ctx context.Context, nodeID string) error]

	// aliasResolver maps a scheduling rule's model name onto the model it
	// governs, so a rule can be keyed by an alias. Installed once at startup
	// (see SetAliasResolver); nil means every rule governs its own name.
	// Held in an atomic.Pointer for the same reason as the hooks above: the
	// startup wiring writes it while request handling reads it.
	aliasResolver atomic.Pointer[AliasResolver]

	// memoryPolicy reads the cluster memory settings (see node_limits.go);
	// nil means DefaultMemoryPolicy.
	memoryPolicy atomic.Pointer[MemoryPolicySource]

	// splitAttachments reads the active model-split workers attached to the
	// nodes (see split_capacity.go); nil counts no split memory.
	splitAttachments atomic.Pointer[SplitAttachmentSource]

	// heartbeatCheckpoint bounds how often a beat that carries only a fresher
	// timestamp reaches the database. Zero writes every beat.
	heartbeatCheckpoint time.Duration
	hbMu                sync.Mutex
	hbLastWrite         map[string]heartbeatSnapshot

	// loadHist feeds NodeWithExtras.LoadHistory.
	loadHist loadHistory
	lastLogs LastLogs

	// telemetry keeps the throughput, latency and GPU readings of each node
	// and their short history, in memory. See Telemetry. telemetrySync shares
	// what this frontend observes with the others; nil until
	// StartTelemetrySync.
	telemetryOnce sync.Once
	telemetryHub  *hosttelemetry.Hub
	// thisMachine is set on a worker pool only, see CountThisMachine.
	thisMachine   atomic.Pointer[hosttelemetry.Hub]
	telemetrySync atomic.Pointer[telemetrySync]
	// history reads the stored history of the nodes. See History.
	history atomic.Pointer[hosthistory.Service]

	// drainTimeout is the default deadline of a drain that names none. Zero
	// means DefaultDrainTimeout. See drain.go.
	drainTimeout atomic.Int64
}

// SetNewHolderHook registers what must happen before another holder takes the
// name, and with it the id, of a node: state outside the registry can hold
// rights of the former one under that id. An error refuses the registration.
func (r *NodeRegistry) SetNewHolderHook(fn func(ctx context.Context, nodeID string) error) {
	r.newHolderHook.Store(&fn)
}

// AddReplicaRemovedHook registers a callback invoked after a replica row for
// (modelName, nodeID) is removed from the registry. replicaIndex is the
// specific replica removed, or negative to mean "all replicas of the node".
// Every registered hook fires; registering one never displaces another.
// Called at startup before serving. Safe to leave unregistered (no-op).
func (r *NodeRegistry) AddReplicaRemovedHook(fn func(modelName, nodeID string, replicaIndex int)) {
	if fn == nil {
		return
	}
	for {
		current := r.replicaRemovedHooks.Load()
		existing := r.loadReplicaRemovedHooks()
		updated := make([]func(string, string, int), 0, len(existing)+1)
		updated = append(updated, existing...)
		updated = append(updated, fn)
		if r.replicaRemovedHooks.CompareAndSwap(current, &updated) {
			return
		}
	}
}

// loadReplicaRemovedHooks returns the currently registered hooks, or nil when
// none are registered.
func (r *NodeRegistry) loadReplicaRemovedHooks() []func(modelName, nodeID string, replicaIndex int) {
	if p := r.replicaRemovedHooks.Load(); p != nil {
		return *p
	}
	return nil
}

// fireReplicaRemoved invokes every registered replica-removed hook. A negative
// replicaIndex means all replicas of (modelName, nodeID). Nil-safe.
func (r *NodeRegistry) fireReplicaRemoved(modelName, nodeID string, replicaIndex int) {
	for _, fn := range r.loadReplicaRemovedHooks() {
		fn(modelName, nodeID, replicaIndex)
	}
}

// hasReplicaRemovedHook reports whether any hook is registered, so bulk delete
// paths can skip the extra enumeration query when nothing is listening.
func (r *NodeRegistry) hasReplicaRemovedHook() bool {
	return len(r.loadReplicaRemovedHooks()) > 0
}

// nodeModelNames returns the DISTINCT model names that have node_models rows
// for nodeID, using db (which may be a transaction handle). Used by the bulk
// node-scoped delete paths (Register re-register cleanup, MarkOffline,
// MarkDraining, Deregister) to capture what will be removed BEFORE the delete
// so they can fire the replica-removed hook once per distinct model afterwards
// and keep the prefix-cache index from pointing at a node that no longer hosts
// the model. Skips the query entirely when no hook is set (these are lifecycle
// ops, not the request hot path, but the query is pure overhead with no hook).
func (r *NodeRegistry) nodeModelNames(ctx context.Context, db *gorm.DB, nodeID string) []string {
	if !r.hasReplicaRemovedHook() {
		return nil
	}
	var names []string
	if err := db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ?", nodeID).
		Distinct().
		Pluck("model_name", &names).Error; err != nil {
		// Non-fatal: proceed with the delete, just skip hook invalidation.
		// A stale prefix-cache entry self-heals on the next routing miss.
		xlog.Warn("Failed to enumerate node models before bulk delete; skipping prefix-cache invalidation", "node", nodeID, "error", err)
		return nil
	}
	return names
}

// heartbeatSnapshot is the last state actually persisted for a node, so the
// next beat can tell an idle refresh from a real change.
type heartbeatSnapshot struct {
	writtenAt time.Time
	// availableVRAM is stored CAPPED by vramCeiling, because that is what the
	// available_vram column holds. vramCeiling is the node's resolved VRAM
	// budget (0 = none) as read on the last durable write, cached so a
	// suppressed beat costs no query at all.
	availableVRAM uint64
	vramCeiling   uint64
	// vramTotal is the raw total the ceiling was applied against.
	vramTotal       uint64
	availableRAM    uint64
	availableDisk   uint64
	reclaimableDisk uint64
	totalVRAM       uint64
	totalDisk       uint64
	gpuVendor       string
}

// heartbeatMaterialDelta is how far a reading must move before it is worth a
// write on its own. The scheduler places against free VRAM, so drift smaller
// than this cannot change a placement decision.
const heartbeatMaterialDelta = 256 << 20 // 256 MiB

// NewNodeRegistry creates a NodeRegistry and auto-migrates the schema.
// Uses a PostgreSQL advisory lock to prevent concurrent migration races
// when multiple instances (frontend + workers) start at the same time.
func NewNodeRegistry(db *gorm.DB) (*NodeRegistry, error) {
	if err := advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		if err := prepareLoadJobKeyMigration(db); err != nil {
			return err
		}
		if err := db.AutoMigrate(&BackendNode{}, &NodeModel{}, &NodeLabel{}, &ModelSchedulingConfig{}, &PendingBackendOp{}, &ModelLoadInfo{}, &ModelLoadJob{}, &ModelConfigState{}, &NodeSplitReport{}, &NodeStagedModel{}, &NodeBackendRuns{}); err != nil {
			return err
		}
		if err := migrateLoadJobKey(db); err != nil {
			return err
		}
		if err := dropRemovedNodeColumns(db); err != nil {
			return err
		}
		return backfillNodeApprovals(db)
	}); err != nil {
		return nil, fmt.Errorf("migrating node tables: %w", err)
	}

	// Rows written before the generation column existed get one, so they follow
	// the same reclaim rules as any other job.
	if err := advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		return backfillLoadJobGenerations(context.Background(), db)
	}); err != nil {
		return nil, fmt.Errorf("backfilling load job generations: %w", err)
	}

	// Rules written before scheduling rules could be keyed by an alias have no
	// stored target. They are all direct rules, so their target is their own
	// name, and the eviction guard needs the column filled in to match them.
	_ = advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		return db.Exec(`UPDATE model_scheduling_configs SET target_model = model_name
			WHERE target_model IS NULL OR target_model = ''`).Error
	})

	// One-shot cleanup of queue rows that can never drain: ops targeted at
	// agent workers (wrong subscription set), at non-existent nodes, or with
	// an empty backend name. The guard in enqueueAndDrainBackendOp prevents
	// new ones from being written, but rows persisted by earlier versions
	// keep the reconciler busy retrying a permanently-failing NATS request
	// every 30s. Guarded by the same migration advisory lock so only one
	// frontend runs it.
	_ = advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		res := db.Exec(`
			DELETE FROM pending_backend_ops
			WHERE backend = ''
			   OR node_id NOT IN (SELECT id FROM backend_nodes WHERE node_type = ? OR node_type = '')
		`, NodeTypeBackend)
		if res.Error != nil {
			xlog.Warn("Failed to prune malformed pending_backend_ops rows", "error", res.Error)
			return res.Error
		}
		if res.RowsAffected > 0 {
			xlog.Info("Pruned pending_backend_ops rows (wrong node type or empty backend)", "count", res.RowsAffected)
		}
		return nil
	})

	// heartbeatCheckpoint stays zero here: the registry writes every beat
	// until the application wires the configured interval, so embedders and
	// tests keep the historical behaviour.
	return &NodeRegistry{
		db:          db,
		hbLastWrite: make(map[string]heartbeatSnapshot),
	}, nil
}

// removedNodeColumns are columns of backend_nodes that nothing reads any more:
// attached_epoch was the epoch of the old change of carrier that a worker had
// followed.
var removedNodeColumns = []string{"attached_epoch"}

// dropRemovedNodeColumns drops the removedNodeColumns that a database still
// has. It uses the migrator of gorm, so it runs on PostgreSQL and on SQLite.
func dropRemovedNodeColumns(db *gorm.DB) error {
	m := db.Migrator()
	for _, col := range removedNodeColumns {
		if !m.HasColumn(&BackendNode{}, col) {
			continue
		}
		if err := m.DropColumn(&BackendNode{}, col); err != nil {
			return fmt.Errorf("dropping column backend_nodes.%s: %w", col, err)
		}
	}
	return nil
}

// resolveVRAMBudgetBytes turns a budget string into an absolute byte ceiling
// against the node's raw total VRAM, clamped to that total. 0 means no cap or
// unparseable (fail-open at this layer; the endpoint validates input).
func (r *NodeRegistry) resolveVRAMBudgetBytes(budget string, totalVRAM uint64) uint64 {
	if budget == "" {
		return 0
	}
	b, err := vrambudget.Parse(budget)
	if err != nil {
		xlog.Warn("Ignoring invalid node VRAM budget", "budget", budget, "error", err)
		return 0
	}
	return b.Ceiling(totalVRAM)
}

// ResolveVRAMBudgetBytesForTest exposes resolveVRAMBudgetBytes for tests.
func (r *NodeRegistry) ResolveVRAMBudgetBytesForTest(budget string, totalVRAM uint64) uint64 {
	return r.resolveVRAMBudgetBytes(budget, totalVRAM)
}

// capAvailable applies a node's resolved budget ceiling to a reported free
// VRAM figure. ceilingBytes == 0 means no cap. The budget keeps
// total - ceiling of the node's memory out of reach, so the free VRAM the
// scheduler may use is the reported free minus that reserve: a node with a
// 12 GB budget on 24 GB that already uses 4 GB has 8 GB left, not 12.
// Without a known total the ceiling is applied as a plain cap.
func capAvailable(reported, ceilingBytes, totalBytes uint64) uint64 {
	if ceilingBytes == 0 {
		return reported
	}
	if totalBytes == 0 || ceilingBytes >= totalBytes {
		return min(reported, ceilingBytes)
	}
	reserve := totalBytes - ceilingBytes
	if reported <= reserve {
		return 0
	}
	return reported - reserve
}

// Register adds or updates a backend node.
// If autoApprove is true, the node goes directly to "healthy" status.
// If false, new nodes start in "pending" status and must be approved by an admin.
// On re-registration (same name), a node that was approved returns to "healthy"
// and a node that was not stays "pending", whatever its status was: the
// approval is the approved_at column (see approval.go).
//
// Register is for a caller that showed that it is the node of that name: with
// the own credential of the node, or from the peer that the node is pinned to.
// Any other registration under an existing name is RegisterNewHolder.
func (r *NodeRegistry) Register(ctx context.Context, node *BackendNode, autoApprove bool) error {
	return r.register(ctx, node, autoApprove, true)
}

// RegisterNewHolder is Register for a caller that did not show that it is the
// node that holds the name: it came with a join token, with the registration
// token, or with nothing on a frontend with open registration. It takes the
// row and its settings, as Register does, and it does not take the approval:
// that was given to the node that held the credential. Unless autoApprove is
// set, the node waits for approval as a new node does.
func (r *NodeRegistry) RegisterNewHolder(ctx context.Context, node *BackendNode, autoApprove bool) error {
	return r.register(ctx, node, autoApprove, false)
}

func (r *NodeRegistry) register(ctx context.Context, node *BackendNode, autoApprove, sameHolder bool) error {
	node.Weight = NormalizeNodeWeight(node.Weight)
	node.LastHeartbeat = time.Now()
	node.ReclaimProtocolAt = nil
	if node.ReclaimProtocol > 0 {
		at := node.LastHeartbeat
		node.ReclaimProtocolAt = &at
	}
	hasCPUTelemetry := node.CPULogicalCores > 0 || node.CPUUsagePercent != 0 || node.CPULoad1 != 0
	node.CPUUsagePercent = clampCPUUsage(node.CPUUsagePercent)

	// Try to find existing node by name
	var existing BackendNode
	err := r.db.WithContext(ctx).Where("name = ?", node.Name).First(&existing).Error
	if err == nil {
		// A node that joined over P2P belongs to its peer, and a node that
		// registered with the registration token belongs to that path. Neither
		// may take the name of the other: a holder of the registration token
		// would otherwise take over a P2P worker by its name, and a paired
		// worker would take over a node it never was.
		if existing.PeerID != node.PeerID {
			return fmt.Errorf("%w: node %s", ErrNodePinned, node.Name)
		}
		if hook := r.newHolderHook.Load(); hook != nil && !sameHolder {
			if err := (*hook)(ctx, existing.ID); err != nil {
				return fmt.Errorf("node %s has a new holder: %w", node.Name, err)
			}
		}
		// Re-registration (node restart): preserve ID, respect approval history
		node.ID = existing.ID
		r.loadHist.forgetTotalRAM(existing.ID)
		// A node that registers again may bind its split host to a new peer,
		// for example after it lost its key.
		if err := unpinSplitPeer(r.db.WithContext(ctx), existing.ID); err != nil {
			return err
		}
		// The approval is read from its own record. The status is not one: a
		// node that waits for approval and stops is not thereby approved.
		// An approval is for one holder of the credential and for one type of
		// node: an agent worker is given other work than a backend worker.
		node.ApprovedAt = nil
		if sameHolder && nodeTypeOf(&existing) == nodeTypeOf(node) {
			node.ApprovedAt = existing.ApprovedAt
		}
		if node.ApprovedAt == nil && autoApprove {
			node.ApprovedAt = &node.LastHeartbeat
		}
		if node.ApprovedAt != nil {
			node.Status = StatusHealthy
		} else {
			node.Status = StatusPending
		}
		// Preserve admin overrides from re-registration. Without this,
		// every worker restart silently reverts the UI-set value back to
		// the worker's CLI flag (default 1) — a footgun for operators who
		// configure capacity from the UI without touching the worker flag.
		updateDB := r.db.WithContext(ctx).Model(&existing)
		if existing.MaxReplicasPerModelManuallySet {
			updateDB = updateDB.Omit("max_replicas_per_model", "max_replicas_per_model_manually_set")
			// Reflect the persisted value back so the caller sees what the
			// scheduler will actually use.
			node.MaxReplicasPerModel = existing.MaxReplicasPerModel
			node.MaxReplicasPerModelManuallySet = true
		}
		if existing.WeightManuallySet {
			updateDB = updateDB.Omit("weight", "weight_manually_set")
			node.Weight = existing.Weight
			node.WeightManuallySet = true
		}
		if existing.SplitServerManuallySet {
			updateDB = updateDB.Omit("split_server", "split_server_manually_set")
			node.SplitServer = existing.SplitServer
			node.SplitServerManuallySet = true
		}
		// Preserve an admin-set VRAM budget across worker re-registration;
		// otherwise the worker's budget, else the cluster default, applies.
		if existing.VRAMBudgetManuallySet {
			node.VRAMBudget = existing.VRAMBudget
			node.VRAMBudgetManuallySet = true
		} else {
			node.VRAMBudget = r.effectiveVRAMBudget(node)
		}
		// Resolve the effective budget against the (possibly updated) raw total
		// VRAM and cap the reported available so the SQL scheduler places against
		// budgeted capacity. TotalVRAM is written raw.
		node.VRAMBudgetBytes = r.resolveVRAMBudgetBytes(node.VRAMBudget, node.TotalVRAM)
		node.AvailableVRAM = capAvailable(node.AvailableVRAM, node.VRAMBudgetBytes, node.TotalVRAM)
		if err := updateDB.Updates(node).Error; err != nil {
			return fmt.Errorf("updating node %s: %w", node.Name, err)
		}
		// Updates(struct) skips a nil, so an approval that is not kept is
		// removed here.
		if node.ApprovedAt == nil {
			if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
				Update("approved_at", nil).Error; err != nil {
				return fmt.Errorf("recording that node %s waits for approval: %w", node.Name, err)
			}
			if existing.ApprovedAt != nil {
				xlog.Info("Node waits for approval again: it registered without the credential of the approved node, or as another type",
					"name", node.Name, "id", node.ID, "sameHolder", sameHolder, "type", nodeTypeOf(node), "typeBefore", nodeTypeOf(&existing))
			}
		}
		// The struct Updates above zero-skips fields, so a worker that dropped
		// LOCALAI_VRAM_BUDGET (now reporting an empty budget / 0 ceiling) would
		// leave the previously-stored cap in place, so the operator's env removal
		// would never take effect. For a node whose budget is NOT an admin
		// override, force-write the worker-authoritative budget columns even
		// when empty/zero so removing the budget actually clears the cap.
		// Manual overrides are handled above and keep the admin value untouched.
		if !existing.VRAMBudgetManuallySet {
			if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
				Updates(map[string]any{
					ColVRAMBudget:      node.VRAMBudget,
					ColVRAMBudgetBytes: node.VRAMBudgetBytes,
					ColAvailableVRAM:   node.AvailableVRAM,
				}).Error; err != nil {
				return fmt.Errorf("clearing worker VRAM budget for node %s: %w", node.Name, err)
			}
		}
		// The worker's limits and its memory kind are the worker's to report:
		// write them even when empty or false, which Updates(struct) skips.
		// A worker that registers again ends any drain of its node: it
		// restarted, so it holds no replica to wait for.
		if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
			Updates(map[string]any{ColLimitsWorker: node.LimitsWorker, "unified_memory": node.UnifiedMemory, "drain_deadline": nil}).Error; err != nil {
			return fmt.Errorf("recording the worker limits of node %s: %w", node.Name, err)
		}
		node.LimitsOverride = existing.LimitsOverride
		// The start flag of the worker decides while the admin has not: write
		// it even when false, which Updates(struct) above skips.
		if !existing.SplitServerManuallySet {
			if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
				Update("split_server", node.SplitServer).Error; err != nil {
				return fmt.Errorf("recording the split server declaration of node %s: %w", node.Name, err)
			}
		}
		// Force-write the disk columns. Updates(struct) above zero-skips, and a
		// worker whose models filesystem is 100% full re-registers with
		// available_disk == 0 — the single most important reading there is.
		// Zero-skipping it would leave the last healthy-looking value in place
		// and put the full node straight back into rotation.
		if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
			Updates(map[string]any{
				ColTotalDisk:       node.TotalDisk,
				ColAvailableDisk:   node.AvailableDisk,
				ColReclaimableDisk: node.ReclaimableDisk,
				// Also when 0: a worker that went back to an older version
				// must not keep the claim of the newer one.
				"reclaim_protocol":    node.ReclaimProtocol,
				"reclaim_protocol_at": node.ReclaimProtocolAt,
			}).Error; err != nil {
			return fmt.Errorf("recording disk capacity for node %s: %w", node.Name, err)
		}
		// A successful CPU sample always reports logical cores. Use that as the
		// presence signal so an omitted sample from an older or temporarily
		// failing worker preserves the last reading, while a real 0% reading is
		// still force-written despite GORM's struct zero-value suppression.
		if hasCPUTelemetry {
			if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", node.ID).
				Updates(map[string]any{
					ColCPULogicalCores: node.CPULogicalCores,
					ColCPUUsagePercent: node.CPUUsagePercent,
					ColCPULoad1:        node.CPULoad1,
				}).Error; err != nil {
				return fmt.Errorf("recording CPU telemetry for node %s: %w", node.Name, err)
			}
		}
		// Preserve auth references from existing record.
		// GORM Updates(struct) skips zero-value fields, so the DB retains
		// the old auth_user_id/api_key_id but the caller's struct is empty.
		// Copy them back so the caller can revoke old credentials on re-registration.
		if node.AuthUserID == "" {
			node.AuthUserID = existing.AuthUserID
		}
		if node.APIKeyID == "" {
			node.APIKeyID = existing.APIKeyID
		}
		// Clear stale model records — the node restarted and has nothing loaded.
		// Capture the distinct models and run the bulk delete inside a single
		// transaction so the set of fired hooks equals exactly the set of rows
		// deleted: a SetNodeModel landing between the capture and the delete can
		// no longer be deleted without its hook firing (no interleaving gap).
		// Fire the hooks only after the transaction commits so a rollback does
		// not invalidate the prefix-cache index for a removal that did not
		// persist (the single chokepoint must cover this path too).
		var removedModels []string
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			removedModels = r.nodeModelNames(ctx, tx, existing.ID)
			return tx.Where("node_id = ?", existing.ID).Delete(&NodeModel{}).Error
		}); err != nil {
			xlog.Warn("Failed to clear stale model records on re-register", "node", node.Name, "error", err)
		} else {
			for _, m := range removedModels {
				r.fireReplicaRemoved(m, existing.ID, -1)
			}
		}
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		// Create new node
		if node.ID == "" {
			node.ID = uuid.New().String()
		}
		node.ApprovedAt = nil
		if autoApprove {
			node.Status = StatusHealthy
			node.ApprovedAt = &node.LastHeartbeat
		} else {
			node.Status = StatusPending
		}
		// Resolve the worker's budget, else the cluster default, against the
		// node's raw total VRAM and cap the reported available accordingly.
		node.VRAMBudget = r.effectiveVRAMBudget(node)
		node.VRAMBudgetBytes = r.resolveVRAMBudgetBytes(node.VRAMBudget, node.TotalVRAM)
		node.AvailableVRAM = capAvailable(node.AvailableVRAM, node.VRAMBudgetBytes, node.TotalVRAM)
		if err := r.db.WithContext(ctx).Create(node).Error; err != nil {
			return fmt.Errorf("creating node %s: %w", node.Name, err)
		}
	} else {
		return fmt.Errorf("looking up node %s: %w", node.Name, err)
	}

	xlog.Info("Node registered", "name", node.Name, "address", node.Address, "status", node.Status)
	// Cluster capacity may have changed: a new healthy node, a returning
	// node, or one with different MaxReplicasPerModel. Wake any configs the
	// reconciler put in cooldown — the next tick will re-flag if still
	// unsatisfiable. Best-effort; logged but non-fatal.
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags on register", "error", err)
	}
	return nil
}

// UpdateAuthRefs stores the auto-provisioned user and API key IDs on a node.
func (r *NodeRegistry) UpdateAuthRefs(ctx context.Context, nodeID, authUserID, apiKeyID string) error {
	return r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).Updates(map[string]any{
		"auth_user_id": authUserID,
		"api_key_id":   apiKeyID,
	}).Error
}

// ApproveNode records the approval of a node that waits for one, and sets its
// status to healthy.
func (r *NodeRegistry) ApproveNode(ctx context.Context, nodeID string) error {
	result := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND approved_at IS NULL", nodeID).
		Updates(map[string]any{"status": StatusHealthy, "approved_at": time.Now()})
	if result.Error != nil {
		return fmt.Errorf("approving node %s: %w", nodeID, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("node %s not found or not in pending status", nodeID)
	}
	// pending → healthy adds cluster capacity; clear any cooldown flags so
	// the next reconciler tick can use the new node.
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags on approve", "error", err)
	}
	return nil
}

// setStatus updates a node's status column in the database. It writes the
// status of an approved node only: a node that waits for approval stays
// pending, and the call returns ErrNodeNotApproved.
func (r *NodeRegistry) setStatus(ctx context.Context, nodeID, status string) error {
	updates := map[string]any{"status": status}
	if status != StatusDraining {
		// A node that leaves the draining state is no longer drained.
		updates["drain_deadline"] = nil
	}
	result := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND "+approvedClause, nodeID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("setting node %s to %s: %w", nodeID, status, result.Error)
	}
	if result.RowsAffected == 0 {
		return r.unwritten(ctx, nodeID)
	}
	return nil
}

func transitionStatus(db *gorm.DB, nodeID, expectedStatus, nextStatus string) error {
	result := db.Model(&BackendNode{}).
		Where("id = ? AND status = ? AND "+approvedClause, nodeID, expectedStatus).
		Update("status", nextStatus)
	if result.Error != nil {
		return fmt.Errorf("transitioning node %s from %s to %s: %w", nodeID, expectedStatus, nextStatus, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}

	var node BackendNode
	if err := db.Select("id", "status").First(&node, "id = ?", nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("node %s: %w", nodeID, ErrNodeNotFound)
		}
		return fmt.Errorf("checking node %s after conditional transition: %w", nodeID, err)
	}
	return fmt.Errorf("node %s has status %s, expected %s: %w", nodeID, node.Status, expectedStatus, ErrNodeStatusConflict)
}

// MarkOffline sets a node to offline status and clears its model records.
// Used on graceful shutdown: the node row stays, and with it the approval of
// the node. A node that waits for approval stays pending when its worker
// stops, so that it still waits when the worker comes back.
func (r *NodeRegistry) MarkOffline(ctx context.Context, nodeID string) error {
	if err := r.setStatus(ctx, nodeID, StatusOffline); err != nil && !errors.Is(err, ErrNodeNotApproved) {
		return err
	}
	// An offline node comes back only when the health monitor sees a fresh
	// last_heartbeat, so its next beat must reach the database even if the
	// checkpoint interval has not elapsed. The Heartbeat path forgets the
	// checkpoint too, but only after a beat has already been suppressed.
	r.forgetHeartbeatCheckpoint(nodeID)
	// Clear model records — node is shutting down. Capture the distinct models
	// and run the bulk delete inside a single transaction so the set of fired
	// hooks equals exactly the set of rows deleted: a SetNodeModel landing
	// between the capture and the delete can no longer be deleted without its
	// hook firing (no interleaving gap). The status flip above is a separate,
	// pre-existing operation and routing already filters non-healthy nodes, so
	// it stays outside this transaction. Fire hooks only after commit so a
	// rollback does not invalidate the index for a removal that did not persist.
	var removedModels []string
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		removedModels = r.nodeModelNames(ctx, tx, nodeID)
		return tx.Where("node_id = ?", nodeID).Delete(&NodeModel{}).Error
	}); err != nil {
		xlog.Warn("Failed to clear model records on offline", "node", nodeID, "error", err)
	} else {
		for _, m := range removedModels {
			r.fireReplicaRemoved(m, nodeID, -1)
		}
	}
	return nil
}

// FindNodeWithVRAM returns healthy nodes with at least minBytes effectively-
// available VRAM (available_vram - reserved_vram), ordered idle-first then
// least-loaded. The reserved_vram subtraction is the in-tick soft reservation
// that prevents two scheduling decisions in the same heartbeat window from
// over-committing the same node.
func (r *NodeRegistry) FindNodeWithVRAM(ctx context.Context, minBytes uint64) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	loadedModels := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	subquery := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total_inflight").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	// Try idle nodes with enough effectively-free VRAM first, prefer the one
	// with most free VRAM (after deducting the in-tick reservation).
	var node BackendNode
	err := db.Where("status = ? AND node_type = ? AND (available_vram - reserved_vram - headroom_vram) >= ? AND id NOT IN (?)",
		StatusHealthy, NodeTypeBackend, minBytes, loadedModels).
		Scopes(r.weightTail(ctx, "(available_vram - reserved_vram) DESC")).
		First(&node).Error
	if err == nil {
		return &node, nil
	}

	// Fall back to least-loaded nodes with enough effectively-free VRAM
	err = db.Where("status = ? AND node_type = ? AND (available_vram - reserved_vram - headroom_vram) >= ?",
		StatusHealthy, NodeTypeBackend, minBytes).
		Joins("LEFT JOIN (?) AS load ON load.node_id = backend_nodes.id", subquery).
		Scopes(r.weightTail(ctx, "COALESCE(load.total_inflight, 0) ASC, (backend_nodes.available_vram - backend_nodes.reserved_vram) DESC")).
		First(&node).Error
	if err != nil {
		return nil, fmt.Errorf("no healthy nodes with %d bytes available VRAM: %w", minBytes, err)
	}
	return &node, nil
}

// ErrInsufficientVRAM signals that ReserveVRAM could not deduct the requested
// amount because the node's effectively-free VRAM has dropped below it
// (raced with another scheduler tick or with a heartbeat reset).
var ErrInsufficientVRAM = errors.New("insufficient effectively-free VRAM on node")

// ReserveVRAM atomically deducts `bytes` from the node's effectively-free
// VRAM (available_vram - reserved_vram). The UPDATE's WHERE clause does the
// admission check inside the database so two concurrent scheduling ticks
// can't both succeed when only one fits — whichever lands first reserves
// the slot, the other gets ErrInsufficientVRAM and falls through to the
// next candidate node.
//
// `bytes` may be 0 (e.g. when the model size estimator declines), in which
// case ReserveVRAM is a no-op — leaving accounting alone is preferable to
// reserving 0 (which would still bump no rows but is conceptually wrong).
//
// Worker heartbeats reset reserved_vram to 0 because the worker is the
// authoritative source for actual free VRAM. This is what makes the
// "soft" in soft-reservation: it's only honored within one heartbeat
// window; longer-term accounting comes from the worker's own readings.
func (r *NodeRegistry) ReserveVRAM(ctx context.Context, nodeID string, bytes uint64) error {
	if bytes == 0 {
		return nil
	}
	res := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND (available_vram - reserved_vram) >= ?", nodeID, bytes).
		UpdateColumn(ColReservedVRAM, gorm.Expr("reserved_vram + ?", bytes))
	if res.Error != nil {
		return fmt.Errorf("reserving %d bytes on node %s: %w", bytes, nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrInsufficientVRAM
	}
	return nil
}

// ReleaseVRAM returns previously-reserved bytes to the pool. Called from the
// scheduler's deferred rollback path when LoadModel fails after a successful
// reservation, so the failed in-flight reservation doesn't linger until the
// next heartbeat.
//
// Guarded by `reserved_vram >= bytes` so a duplicate Release can't underflow
// past zero (the column is uint64 — wrap-around would be catastrophic for
// scheduler decisions).
func (r *NodeRegistry) ReleaseVRAM(ctx context.Context, nodeID string, bytes uint64) error {
	if bytes == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND reserved_vram >= ?", nodeID, bytes).
		UpdateColumn(ColReservedVRAM, gorm.Expr("reserved_vram - ?", bytes)).Error
}

// Deregister removes a backend node, its model associations, and any auto-provisioned auth credentials.
func (r *NodeRegistry) Deregister(ctx context.Context, nodeID string) error {
	db := r.db.WithContext(ctx)

	var node BackendNode
	if err := db.Where("id = ?", nodeID).First(&node).Error; err != nil {
		return fmt.Errorf("node %s not found: %w", nodeID, err)
	}

	// Capture the distinct models removed so the prefix-cache index can be
	// invalidated once the transaction commits.
	var removedModels []string
	if err := db.Transaction(func(tx *gorm.DB) error {
		removedModels = r.nodeModelNames(ctx, tx, nodeID)
		if err := tx.Where("node_id = ?", nodeID).Delete(&NodeModel{}).Error; err != nil {
			return fmt.Errorf("deleting node models for %s: %w", nodeID, err)
		}
		if err := tx.Where("id = ?", nodeID).Delete(&BackendNode{}).Error; err != nil {
			return fmt.Errorf("deleting node %s: %w", nodeID, err)
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&NodeSplitReport{}).Error; err != nil {
			return fmt.Errorf("deleting the split report of node %s: %w", nodeID, err)
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&NodeStagedModel{}).Error; err != nil {
			return fmt.Errorf("deleting the staged models of node %s: %w", nodeID, err)
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&NodeBackendRuns{}).Error; err != nil {
			return fmt.Errorf("deleting the backend processes of node %s: %w", nodeID, err)
		}
		// Clean up auto-provisioned auth user (cascades to API keys via FK)
		if node.AuthUserID != "" {
			if err := tx.Exec("DELETE FROM users WHERE id = ?", node.AuthUserID).Error; err != nil {
				xlog.Warn("Failed to clean up agent worker user", "node", node.Name, "userID", node.AuthUserID, "error", err)
				// non-fatal: don't rollback the whole deregistration for auth cleanup
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, m := range removedModels {
		r.fireReplicaRemoved(m, nodeID, -1)
	}
	// The node row is gone, so its checkpoint state is dead weight. Dropping
	// it keeps the map bounded by the number of live nodes on a cluster that
	// churns workers, and makes a re-registration under the same ID write its
	// first beat immediately.
	r.forgetHeartbeatCheckpoint(nodeID)
	r.loadHist.forget(nodeID)
	r.lastLogs.Forget(nodeID)
	r.Telemetry().Forget(nodeID)
	r.shareTelemetry(messaging.NodeTelemetryItem{NodeID: nodeID, Removed: true}, time.Time{})
	return nil
}

// LastLogs returns the ends of the worker logs that this frontend relayed.
func (r *NodeRegistry) LastLogs() *LastLogs { return &r.lastLogs }

// SetHeartbeatCheckpoint bounds durable heartbeat writes. Zero restores a
// write per beat.
func (r *NodeRegistry) SetHeartbeatCheckpoint(d time.Duration) {
	r.hbMu.Lock()
	defer r.hbMu.Unlock()
	r.heartbeatCheckpoint = d
}

// skipHeartbeatWrite reports whether this beat carries nothing the database
// needs yet. It only decides: the caller commits the beat with
// recordHeartbeatWrite once it knows the budget ceiling the columns are
// actually written with.
func (r *NodeRegistry) skipHeartbeatWrite(nodeID string, update *HeartbeatUpdate) bool {
	r.hbMu.Lock()
	defer r.hbMu.Unlock()

	if r.heartbeatCheckpoint <= 0 {
		return false
	}

	prev, seen := r.hbLastWrite[nodeID]
	if !seen {
		return false
	}
	if heartbeatMaterial(prev, update) {
		return false
	}
	return time.Since(prev.writtenAt) < r.heartbeatCheckpoint
}

// heartbeatMaterial reports whether a beat carries something the database needs
// now, given what was last persisted for the node.
//
// Every field is compared against what was last PERSISTED, never merely tested
// for presence. A backend worker's heartbeat body carries total_disk (and
// available_disk, and free RAM) on every single beat by design, so presence
// would make every real beat material and suppress nothing at all: the
// empty-bodied agent workers would be the only nodes that ever benefited.
//
// Comparing against the last persisted value, rather than against the previous
// beat, is also what stops small moves accumulating: drift is always measured
// from the figure the scheduler is actually reading, so a reading that walks
// away in sub-delta steps still writes once the total distance crosses the
// threshold.
func heartbeatMaterial(prev heartbeatSnapshot, update *HeartbeatUpdate) bool {
	if update == nil {
		return false
	}
	if update.GPUVendor != "" && update.GPUVendor != prev.gpuVendor {
		return true
	}
	// A total is a hardware fact, not a fluctuating reading, so any change at
	// all is worth a write and no delta applies.
	if update.TotalVRAM != nil && *update.TotalVRAM != prev.totalVRAM {
		return true
	}
	if update.TotalDisk != nil && *update.TotalDisk != prev.totalDisk {
		return true
	}
	// The CAPPED reading is compared, because capAvailable is what the column
	// stores. On a node with a VRAM budget whose raw free reading oscillates
	// above the ceiling, comparing the raw value makes every beat look material
	// while the persisted value never moves, so suppression is defeated on
	// precisely the nodes that have a budget set.
	if update.AvailableVRAM != nil &&
		absDiff(capAvailable(*update.AvailableVRAM, prev.vramCeiling, prev.vramTotal), prev.availableVRAM) > heartbeatMaterialDelta {
		return true
	}
	if update.AvailableRAM != nil && absDiff(*update.AvailableRAM, prev.availableRAM) > heartbeatMaterialDelta {
		return true
	}
	if update.AvailableDisk != nil && absDiff(*update.AvailableDisk, prev.availableDisk) > heartbeatMaterialDelta {
		return true
	}
	if update.ReclaimableDisk != nil && absDiff(*update.ReclaimableDisk, prev.reclaimableDisk) > heartbeatMaterialDelta {
		return true
	}
	return false
}

// recordHeartbeatWrite snapshots what a beat is about to persist, so the next
// beat compares like with like. ceiling is the VRAM budget the write resolved;
// it is kept so the next beat can cap its own reading without re-reading the
// column, and free VRAM is stored capped for the same reason the column is.
func (r *NodeRegistry) recordHeartbeatWrite(nodeID string, update *HeartbeatUpdate, ceiling, total uint64) {
	r.hbMu.Lock()
	defer r.hbMu.Unlock()

	if r.heartbeatCheckpoint <= 0 {
		return
	}

	next := r.hbLastWrite[nodeID]
	next.writtenAt = time.Now()
	next.vramCeiling = ceiling
	next.vramTotal = total
	if update != nil {
		if update.GPUVendor != "" {
			next.gpuVendor = update.GPUVendor
		}
		if update.TotalVRAM != nil {
			next.totalVRAM = *update.TotalVRAM
		}
		if update.TotalDisk != nil {
			next.totalDisk = *update.TotalDisk
		}
		if update.AvailableVRAM != nil {
			next.availableVRAM = capAvailable(*update.AvailableVRAM, ceiling, next.vramTotal)
		}
		if update.AvailableRAM != nil {
			next.availableRAM = *update.AvailableRAM
		}
		if update.AvailableDisk != nil {
			next.availableDisk = *update.AvailableDisk
		}
		if update.ReclaimableDisk != nil {
			next.reclaimableDisk = *update.ReclaimableDisk
		}
	}
	r.hbLastWrite[nodeID] = next
}

// forgetHeartbeatCheckpoint drops a node's suppression state so its next beat
// writes unconditionally.
func (r *NodeRegistry) forgetHeartbeatCheckpoint(nodeID string) {
	r.hbMu.Lock()
	defer r.hbMu.Unlock()
	delete(r.hbLastWrite, nodeID)
}

func absDiff(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return b - a
}

// HeartbeatUpdate contains optional fields to update on heartbeat.
type HeartbeatUpdate struct {
	AvailableVRAM *uint64 `json:"available_vram,omitempty"`
	TotalVRAM     *uint64 `json:"total_vram,omitempty"`
	AvailableRAM  *uint64 `json:"available_ram,omitempty"`
	// AvailableDisk / TotalDisk describe the worker's models filesystem.
	// Pointers so a worker that cannot read them omits the fields rather than
	// reporting a zero the scheduler would act on.
	AvailableDisk   *uint64  `json:"available_disk,omitempty"`
	ReclaimableDisk *uint64  `json:"reclaimable_disk,omitempty"`
	ReclaimProtocol int      `json:"reclaim_protocol,omitempty"`
	TotalDisk       *uint64  `json:"total_disk,omitempty"`
	GPUVendor       string   `json:"gpu_vendor,omitempty"`
	CPUUsagePercent *float64 `json:"cpu_usage_percent,omitempty"`
	CPULoad1        *float64 `json:"cpu_load_1,omitempty"`
	// WorkerIncarnation is the worker process identity. See BackendNode.
	WorkerIncarnation string `json:"worker_incarnation,omitempty"`

	// The route report. A worker sends it in every heartbeat: the routes its
	// operator gave it (Routes, never empty in a report, so it tells a report
	// from its absence), the routes it holds and is connected on (Attached), and
	// why each of the others is not (RouteError).
	Routes     []string `json:"routes,omitempty"`
	Attached   []string `json:"attached,omitempty"`
	RouteError string   `json:"route_error,omitempty"`
	// The tunnel the worker holds: its transport ("websocket" or "p2p"), and
	// for P2P the path and whether a relay limits it. See BackendNode.
	TunnelTransport string `json:"tunnel_transport,omitempty"`
	TunnelPath      string `json:"tunnel_path,omitempty"`
	TunnelLimited   bool   `json:"tunnel_limited,omitempty"`

	// Optional GPU readings of the worker. A worker that has no reading, or an
	// older worker, sends none of them. They are kept in memory for the nodes
	// API and are never written to the database.
	GPUUtilizationPercent *float64 `json:"gpu_utilization_percent,omitempty"`
	PowerWatts            *float64 `json:"power_watts,omitempty"`
	GPUTemperatureC       *float64 `json:"gpu_temperature_c,omitempty"`

	// BackendRuns are the records of the backend processes of the worker, the
	// newest first. A worker sends them when one changed, and again every
	// BackendRunsResend. nil says nothing: an older worker never sends them.
	BackendRuns *[]model.BackendRun `json:"backend_runs,omitempty"`
}

// HasGPUTelemetry reports whether the beat carries any GPU reading.
func (u HeartbeatUpdate) HasGPUTelemetry() bool {
	return u.GPUUtilizationPercent != nil || u.PowerWatts != nil || u.GPUTemperatureC != nil
}

// RouteReport returns the route report of a heartbeat, and false when the
// worker sent none. The routes the worker was given are stored in the follow
// column, and why some are not held in follow_error.
func (u HeartbeatUpdate) RouteReport() (RouteReport, bool) {
	if len(u.Routes) == 0 {
		return RouteReport{}, false
	}
	return RouteReport{
		Attached:    parseRoutes(u.Attached),
		Follow:      parseRoutes(u.Routes),
		FollowError: utils.TruncateUTF8(u.RouteError, followErrorMax),
		Tunnel:      parseTunnelRoute(u.TunnelTransport, u.TunnelPath, u.TunnelLimited),
	}, true
}

func clampCPUUsage(usage float64) float64 {
	if math.IsNaN(usage) || usage < 0 {
		return 0
	}
	if usage > 100 {
		return 100
	}
	return usage
}

// Heartbeat updates the heartbeat timestamp and status for a node.
// Nodes in "pending" or "offline" status stay in their current status —
// they must be approved or re-register respectively.
func (r *NodeRegistry) Heartbeat(ctx context.Context, nodeID string, update *HeartbeatUpdate) (err error) {
	db := r.db.WithContext(ctx)

	// Sampled before the checkpoint decision: a beat the database skips still
	// carries a reading.
	vramUsed, load := r.recordLoad(ctx, nodeID, update)
	ramUsed := r.ramUsedPercent(ctx, nodeID, update)
	// Telemetry is kept only for a beat of a known node, so that a beat for an
	// unknown ID cannot grow the in-memory state.
	defer func() {
		if err == nil {
			r.recordTelemetry(nodeID, update, vramUsed, ramUsed, load)
		}
	}()

	// Decided BEFORE the updates map is built, because building that map costs
	// a SELECT for the node's VRAM budget ceiling, and a beat the database does
	// not need must not pay for a query: per-beat control-plane queries are the
	// load this checkpointing exists to remove. The decision reuses the ceiling
	// cached on the last durable write, so it can be at most one checkpoint
	// interval out of date. That costs at most one extra or one late write; it
	// cannot persist a wrong figure, because the write path below re-reads the
	// ceiling before it caps anything.
	if r.skipHeartbeatWrite(nodeID, update) {
		return nil
	}

	updates := map[string]any{
		ColLastHeartbeat: time.Now(),
	}

	var ceiling, total uint64
	if update != nil {
		if update.AvailableVRAM != nil {
			// Cap the reported available against the node's resolved budget
			// ceiling (0 = none) so the SQL scheduler only ever sees budgeted
			// capacity. TotalVRAM stays raw (written below).
			var headroom uint64
			ceiling, total, headroom = r.vramCeiling(ctx, nodeID)
			if update.TotalVRAM != nil {
				total = *update.TotalVRAM
			}
			updates[ColAvailableVRAM] = capAvailable(*update.AvailableVRAM, ceiling, total)
			updates[ColHeadroomVRAM] = headroom
			// The worker is the source of truth for actual free VRAM.
			// Whenever it sends us a fresh reading, the in-tick soft
			// reservation is no longer needed — clear it. (See ReserveVRAM.)
			updates[ColReservedVRAM] = uint64(0)
		}
		if update.TotalVRAM != nil {
			updates[ColTotalVRAM] = *update.TotalVRAM
		}
		if update.AvailableRAM != nil {
			updates[ColAvailableRAM] = *update.AvailableRAM
		}
		// Written unconditionally when reported, INCLUDING zero: a full disk
		// reports 0 free, and that is the reading the scheduler must act on.
		if update.AvailableDisk != nil {
			updates[ColAvailableDisk] = *update.AvailableDisk
		}
		if update.ReclaimableDisk != nil {
			updates[ColReclaimableDisk] = *update.ReclaimableDisk
		}
		if update.TotalDisk != nil {
			updates[ColTotalDisk] = *update.TotalDisk
		}
		if update.GPUVendor != "" {
			updates[ColGPUVendor] = update.GPUVendor
		}
		if update.CPUUsagePercent != nil {
			updates[ColCPUUsagePercent] = clampCPUUsage(*update.CPUUsagePercent)
		}
		if update.CPULoad1 != nil {
			updates[ColCPULoad1] = *update.CPULoad1
		}
	}

	// Recorded with the ceiling this write actually resolved, so the snapshot
	// and the column always measure the same quantity.
	r.recordHeartbeatWrite(nodeID, update, ceiling, total)

	// Only update all fields (including status promotion) for active nodes.
	// Pending and offline nodes must go through approval or re-registration.
	result := db.Model(&BackendNode{}).
		Where("id = ? AND status NOT IN ? AND "+approvedClause, nodeID, []string{StatusPending, StatusOffline}).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("heartbeat for %s: %w", nodeID, result.Error)
	}
	if result.RowsAffected == 0 {
		// Pending or offline. Its recovery depends on the health monitor
		// seeing a fresh timestamp, so this node must never be suppressed.
		r.forgetHeartbeatCheckpoint(nodeID)
		// May be pending or offline — still update heartbeat timestamp
		result = db.Model(&BackendNode{}).Where("id = ?", nodeID).Update(ColLastHeartbeat, time.Now())
		if result.Error != nil {
			return fmt.Errorf("heartbeat for %s: %w", nodeID, result.Error)
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("node %s not found", nodeID)
		}
	}
	return nil
}

// List returns all registered nodes.
func (r *NodeRegistry) List(ctx context.Context) ([]BackendNode, error) {
	var nodes []BackendNode
	if err := r.db.WithContext(ctx).Order("name").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	return nodes, nil
}

// HealthyBackendCapabilities returns the deduplicated meta-backend capability
// strings of every healthy backend node.
//
// Backend discovery on the controller unions these so a GPU-only backend that
// no node can run today stays hidden, while one that any worker can run is
// offered. Only healthy backend nodes count — the same predicate the scheduler
// places against — so an offline worker does not keep advertising hardware the
// cluster cannot currently use.
func (r *NodeRegistry) HealthyBackendCapabilities(ctx context.Context) ([]string, error) {
	var nodes []BackendNode
	if err := r.db.WithContext(ctx).
		Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend).
		Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("listing healthy backend node capabilities: %w", err)
	}

	seen := make(map[string]struct{}, len(nodes))
	capabilities := make([]string, 0, len(nodes))
	for _, node := range nodes {
		capability := node.Capability
		if capability == "" {
			capability = system.CapabilityFromGPU(node.GPUVendor, node.TotalVRAM)
		}
		if _, dup := seen[capability]; dup {
			continue
		}
		seen[capability] = struct{}{}
		capabilities = append(capabilities, capability)
	}
	return capabilities, nil
}

// Get returns a single node by ID.
func (r *NodeRegistry) Get(ctx context.Context, nodeID string) (*BackendNode, error) {
	var node BackendNode
	if err := r.db.WithContext(ctx).First(&node, "id = ?", nodeID).Error; err != nil {
		return nil, fmt.Errorf("getting node %s: %w", nodeID, err)
	}
	return &node, nil
}

// GetWithExtras returns a single node enriched with the same computed fields as
// ListWithExtras (labels, loaded-model count, in-flight total). The plain Get
// returns a bare BackendNode whose Labels live in a separate table, so the node
// detail view needs this to show a node's existing labels and live counts.
func (r *NodeRegistry) GetWithExtras(ctx context.Context, nodeID string) (*NodeWithExtras, error) {
	node, err := r.Get(ctx, nodeID)
	if err != nil {
		return nil, err
	}

	labels := make(map[string]string)
	nodeLabels, err := r.GetNodeLabels(ctx, nodeID)
	if err != nil {
		xlog.Warn("GetWithExtras: failed to get labels", "node", nodeID, "error", err)
	} else {
		for _, l := range nodeLabels {
			labels[l.Key] = l.Value
		}
	}

	var modelCount int64
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Where("node_models.node_id = ? AND node_models.state = ?", nodeID, "loaded").
		Count(&modelCount).Error; err != nil {
		xlog.Warn("GetWithExtras: failed to get model count", "node", nodeID, "error", err)
	}

	var inFlight struct{ Total int }
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Select("COALESCE(SUM(in_flight), 0) as total").
		Where("node_models.node_id = ? AND node_models.state = ?", nodeID, "loaded").
		Scan(&inFlight).Error; err != nil {
		xlog.Warn("GetWithExtras: failed to get in-flight count", "node", nodeID, "error", err)
	}

	return &NodeWithExtras{
		BackendNode:     *node,
		ModelCount:      int(modelCount),
		InFlightCount:   inFlight.Total,
		Labels:          labels,
		LoadHistory:     r.loadHist.snapshot(nodeID),
		Telemetry:       r.Telemetry().LiveTelemetry(nodeID),
		LeavingReplicas: leavingReplicas(node.Status, int(modelCount)),
		MemoryEviction:  r.memoryEvictionOf(node),
		SplitCapacity:   r.splitCapacitiesForNodes(ctx, []BackendNode{*node})[node.ID],
	}, nil
}

// SetTunnelTokenHash stores the hash of the tunnel credential of a node. An
// empty hash clears it. It writes the one column on its own because Register
// updates from a struct, and a struct update skips an empty value, so it could
// not clear a credential.
func (r *NodeRegistry) SetTunnelTokenHash(ctx context.Context, nodeID, hash string) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).Update("tunnel_token_hash", hash)
	if res.Error != nil {
		return fmt.Errorf("storing the tunnel credential of node %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("storing the tunnel credential of node %s: %w", nodeID, gorm.ErrRecordNotFound)
	}
	return nil
}

// SetNodeCredential stores the hash of the own credential of a node, the join
// token that it registered with (empty when none) and the connections that
// token allowed. It replaces the previous
// credential, which stops working at once.
func (r *NodeRegistry) SetNodeCredential(ctx context.Context, nodeID, hash, joinTokenID, joinRoutes string) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"node_token_hash": hash, "join_token_id": joinTokenID, "join_routes": joinRoutes})
	if res.Error != nil {
		return fmt.Errorf("storing the credential of node %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("storing the credential of node %s: %w", nodeID, gorm.ErrRecordNotFound)
	}
	return nil
}

// HashNodeSecret is the hash that the database holds for the credential of a
// node, or for any other secret that a worker presents.
func HashNodeSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// NodeCredentialMatches reports whether secret is the credential of the node, in
// constant time. A node with no credential matches nothing.
func NodeCredentialMatches(node *BackendNode, secret string) bool {
	if node == nil || node.NodeTokenHash == "" || secret == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(HashNodeSecret(secret)), []byte(node.NodeTokenHash)) == 1
}

// ClearAddresses removes the addresses of a node. A worker that holds only a
// tunnel advertises none, and Register does not clear a column when the new
// value is empty, so a node that registered with addresses before would keep
// them.
func (r *NodeRegistry) ClearAddresses(ctx context.Context, nodeID string) error {
	err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"address": "", "http_address": ""}).Error
	if err != nil {
		return fmt.Errorf("clearing the addresses of node %s: %w", nodeID, err)
	}
	return nil
}

// GetByName returns a single node by name.
func (r *NodeRegistry) GetByName(ctx context.Context, name string) (*BackendNode, error) {
	var node BackendNode
	if err := r.db.WithContext(ctx).First(&node, "name = ?", name).Error; err != nil {
		return nil, fmt.Errorf("getting node by name %s: %w", name, err)
	}
	return &node, nil
}

// MarkUnhealthy sets a node status to unhealthy. Deliberately status-only:
// callers fire this on transient triggers (a single ErrNoRoute from
// managers_distributed / reconciler) where the next heartbeat is expected to
// flip the node back to healthy, and cascade-deleting node_models here would
// force a full model reload on every brief NATS hiccup. Stale rows are reaped
// by the per-model health probe (on by default; see HealthMonitor) and by
// MarkOffline when the heartbeat really has gone away.
//
// A draining node stays draining: the drain is an operator decision that a
// transient route error must not undo, and the health monitor would otherwise
// promote the node back to healthy on its next live beat. A node that waits
// for approval stays pending.
func (r *NodeRegistry) MarkUnhealthy(ctx context.Context, nodeID string) error {
	result := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND status <> ? AND "+approvedClause, nodeID, StatusDraining).
		Updates(map[string]any{"status": StatusUnhealthy, "drain_deadline": nil})
	if result.Error != nil {
		return fmt.Errorf("setting node %s to %s: %w", nodeID, StatusUnhealthy, result.Error)
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var n int64
	if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).Count(&n).Error; err != nil {
		return fmt.Errorf("checking node %s: %w", nodeID, err)
	}
	if n == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// MarkHealthy sets the status of an approved node to healthy. For a node that
// waits for approval it returns ErrNodeNotApproved: ApproveNode is the way in.
func (r *NodeRegistry) MarkHealthy(ctx context.Context, nodeID string) error {
	return r.setStatus(ctx, nodeID, StatusHealthy)
}

// FindStaleNodes returns nodes that haven't sent a heartbeat within the given threshold.
// Excludes unhealthy, offline, and pending nodes since they're not actively participating.
func (r *NodeRegistry) FindStaleNodes(ctx context.Context, threshold time.Duration) ([]BackendNode, error) {
	var nodes []BackendNode
	cutoff := time.Now().Add(-threshold)
	if err := r.db.WithContext(ctx).Where("last_heartbeat < ? AND status NOT IN ?", cutoff,
		[]string{StatusUnhealthy, StatusOffline, StatusPending}).
		Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("finding stale nodes: %w", err)
	}
	return nodes, nil
}

// --- NodeModel operations ---

// SetNodeModel records that a replica of a model is loaded on a node.
// replicaIndex identifies which slot on the node this replica occupies
// (0..MaxReplicasPerModel-1). Pass 0 for single-replica scheduling.
func (r *NodeRegistry) SetNodeModel(ctx context.Context, nodeID, modelName string, replicaIndex int, state, address string, initialInFlight int) error {
	revision, _ := r.GetModelConfigRevision(ctx, modelName)
	return r.setNodeModelRevision(ctx, nodeID, modelName, replicaIndex, state, address, initialInFlight, revision, "", false)
}

func (r *NodeRegistry) SetNodeModelRevision(ctx context.Context, nodeID, modelName string, replicaIndex int, state, address string, initialInFlight int, revision, effectiveOptionsHash string) error {
	return r.setNodeModelRevision(ctx, nodeID, modelName, replicaIndex, state, address, initialInFlight, revision, effectiveOptionsHash, true)
}

func (r *NodeRegistry) setNodeModelRevision(ctx context.Context, nodeID, modelName string, replicaIndex int, state, address string, initialInFlight int, revision, effectiveOptionsHash string, revisionRequired bool) error {
	if err := validateRevisionWrite(modelName, revision, revisionRequired); err != nil {
		return err
	}
	now := time.Now()
	// Use Attrs for creation-only fields (ID) and Assign for update-only fields.
	// Attrs is applied only when creating a new record. Assign is applied on
	// both create and update. This prevents overwriting the primary key on
	// subsequent calls for the same (node, model, replica_index).
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireLoadOwnership(ctx, tx); err != nil {
			return err
		}
		if err := requireCurrentRevision(tx, modelName, revision); err != nil {
			return err
		}
		assign := map[string]any{"address": address, "state": state, "last_used": now, "in_flight": initialInFlight,
			"config_revision": revision, "effective_options_hash": effectiveOptionsHash}
		// A row written by a load owner names its attempt, so the reconciler can
		// tell when that attempt is gone.
		if ref, owned := ctx.Value(loadOwnershipKey{}).(LoadJobRef); owned {
			assign["load_generation"] = ref.Generation
		}
		var nm NodeModel
		return tx.Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
			Attrs(NodeModel{ID: uuid.New().String(), NodeID: nodeID, ModelName: modelName, ReplicaIndex: replicaIndex}).
			Assign(assign).
			FirstOrCreate(&nm).Error
	})
}

// SetNodeModelLoadInfo stores the backend type and serialized model options on
// an existing NodeModel record. This metadata is used by the reconciler to
// replicate model loads during scale-up.
func (r *NodeRegistry) SetNodeModelLoadInfo(ctx context.Context, nodeID, modelName string, replicaIndex int, backendType string, optsBlob []byte) error {
	revision, _ := r.GetModelConfigRevision(ctx, modelName)
	return r.setNodeModelLoadInfoRevision(ctx, nodeID, modelName, replicaIndex, backendType, revision, optsBlob, false)
}

func (r *NodeRegistry) SetNodeModelLoadInfoRevision(ctx context.Context, nodeID, modelName string, replicaIndex int, backendType, revision string, optsBlob []byte) error {
	return r.setNodeModelLoadInfoRevision(ctx, nodeID, modelName, replicaIndex, backendType, revision, optsBlob, true)
}

func (r *NodeRegistry) setNodeModelLoadInfoRevision(ctx context.Context, nodeID, modelName string, replicaIndex int, backendType, revision string, optsBlob []byte, revisionRequired bool) error {
	if err := validateRevisionWrite(modelName, revision, revisionRequired); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireLoadOwnership(ctx, tx); err != nil {
			return err
		}
		if err := requireCurrentRevision(tx, modelName, revision); err != nil {
			return err
		}
		return tx.Model(&NodeModel{}).
			Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
			Updates(map[string]any{"backend_type": backendType, "model_opts_blob": optsBlob, "config_revision": revision}).Error
	})
}

// UpsertModelLoadInfo records or replaces the per-model load info in the
// dedicated ModelLoadInfo table. Unlike SetNodeModelLoadInfo (which writes the
// blob onto a specific replica row and dies with it), this survives every
// NodeModel row being removed and so lets the reconciler recover replicas
// after worker death + frontend restart (Bug-1).
//
// ON CONFLICT updates backend_type, model_opts_blob, and updated_at. Two
// frontends dispatching the same model concurrently with slightly different
// opts converge on whichever transaction committed last; that matches the
// existing per-replica blob semantics today.
func (r *NodeRegistry) UpsertModelLoadInfo(ctx context.Context, modelName, backendType string, optsBlob []byte) error {
	revision, _ := r.GetModelConfigRevision(ctx, modelName)
	return r.upsertModelLoadInfoRevision(ctx, modelName, backendType, revision, optsBlob, false)
}

func (r *NodeRegistry) UpsertModelLoadInfoRevision(ctx context.Context, modelName, backendType, revision string, optsBlob []byte) error {
	return r.upsertModelLoadInfoRevision(ctx, modelName, backendType, revision, optsBlob, true)
}

func (r *NodeRegistry) upsertModelLoadInfoRevision(ctx context.Context, modelName, backendType, revision string, optsBlob []byte, revisionRequired bool) error {
	if err := validateRevisionWrite(modelName, revision, revisionRequired); err != nil {
		return err
	}
	now := time.Now()
	rec := ModelLoadInfo{
		ModelName:      modelName,
		BackendType:    backendType,
		ModelOptsBlob:  optsBlob,
		ConfigRevision: revision,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireLoadOwnership(ctx, tx); err != nil {
			return err
		}
		if err := requireCurrentRevision(tx, modelName, revision); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "model_name"}},
			DoUpdates: clause.Assignments(map[string]any{
				"backend_type":    backendType,
				"model_opts_blob": optsBlob,
				"config_revision": revision,
				"updated_at":      now,
			}),
		}).Create(&rec).Error
	})
}

func requireCurrentRevision(tx *gorm.DB, modelName, revision string) error {
	var state ModelConfigState
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("model_name = ?", modelName).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if state.ConfigRevision != revision {
		// Name both sides. "stale model config revision" on its own says only
		// that two hashes differ, which leaves an operator no way to tell an
		// edited configuration from a revision that is not reproducible for one
		// unchanged file.
		return fmt.Errorf("%w (request carries %s, controller holds %s)",
			ErrStaleModelConfigRevision, shortRevision(revision), shortRevision(state.ConfigRevision))
	}
	return nil
}

// shortRevision trims a revision for log and error output. The full value is a
// sha256 hex digest; the leading bytes identify it well enough to compare two.
func shortRevision(revision string) string {
	if revision == "" {
		return "(none)"
	}
	if len(revision) > 12 {
		return revision[:12]
	}
	return revision
}

func validateRevisionWrite(modelName, revision string, revisionRequired bool) error {
	if modelName == "" {
		return fmt.Errorf("model name is required")
	}
	if revisionRequired && revision == "" {
		return fmt.Errorf("config revision is required")
	}
	return nil
}

// currentModelRevision limits node_models queries to rows that are safe to
// publish. Legacy rows remain eligible until a current state exists; once it
// does, only an exact revision match is eligible. The correlated subquery
// deliberately avoids adding a JOIN, so callers that already join
// node_models cannot generate duplicate table aliases on PostgreSQL.
func currentModelRevision(db *gorm.DB) *gorm.DB {
	return db.Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = node_models.model_name) OR node_models.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = node_models.model_name)")
}

// GetModelLoadInfo retrieves the stored backend type and serialized model
// options. Reads from the dedicated ModelLoadInfo table first (survives every
// NodeModel row being deleted); falls back to scanning loaded NodeModel rows
// for the load info stamped before any frontend in this cluster ran an
// UpsertModelLoadInfo (rolling-upgrade transition). Returns
// gorm.ErrRecordNotFound when neither source has an entry.
func (r *NodeRegistry) GetModelLoadInfo(ctx context.Context, modelName string) (backendType string, optsBlob []byte, err error) {
	backendType, _, optsBlob, err = r.GetModelLoadInfoRevision(ctx, modelName)
	return backendType, optsBlob, err
}

func (r *NodeRegistry) GetModelLoadInfoRevision(ctx context.Context, modelName string) (backendType, revision string, optsBlob []byte, err error) {
	var info ModelLoadInfo
	err = r.db.WithContext(ctx).
		Where("model_load_infos.model_name = ?", modelName).
		Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = model_load_infos.model_name) OR (model_load_infos.config_revision <> '' AND model_load_infos.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = model_load_infos.model_name))").
		First(&info).Error
	if err == nil {
		return info.BackendType, info.ConfigRevision, info.ModelOptsBlob, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", nil, err
	}

	var nm NodeModel
	err = r.db.WithContext(ctx).
		Where("model_name = ? AND state = ? AND model_opts_blob IS NOT NULL", modelName, "loaded").
		Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = node_models.model_name) OR node_models.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = node_models.model_name)").
		First(&nm).Error
	if err != nil {
		return "", "", nil, err
	}
	return nm.BackendType, nm.ConfigRevision, nm.ModelOptsBlob, nil
}

func (r *NodeRegistry) GetModelConfigRevision(ctx context.Context, modelName string) (string, error) {
	var state ModelConfigState
	err := r.db.WithContext(ctx).Where("model_name = ?", modelName).First(&state).Error
	if err != nil {
		return "", err
	}
	return state.ConfigRevision, nil
}

// EstablishModelConfigRevision creates the initial current revision without
// ever replacing one. Inference requests use this operation so a late request
// carrying an older config cannot roll controller state backward.
func (r *NodeRegistry) EstablishModelConfigRevision(ctx context.Context, modelName, revision string) error {
	if err := validateRevisionWrite(modelName, revision, true); err != nil {
		return err
	}
	now := time.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state := ModelConfigState{ModelName: modelName, ConfigRevision: revision, CreatedAt: now, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model_name"}}, DoNothing: true}).Create(&state).Error; err != nil {
			return err
		}
		return requireCurrentRevision(tx, modelName, revision)
	})
}

type ModelConfigRevisionTransition struct {
	ModelName      string
	ConfigRevision string
}

func (r *NodeRegistry) AdvanceModelConfigRevision(ctx context.Context, modelName, revision string) ([]NodeModel, error) {
	return r.AdvanceModelConfigRevisions(ctx, []ModelConfigRevisionTransition{{ModelName: modelName, ConfigRevision: revision}})
}

// AdvanceModelConfigRevisions publishes one or more related configuration
// identities in a single transaction. Renames use this boundary so the old
// identity cannot advance when establishing the new identity fails.
func (r *NodeRegistry) AdvanceModelConfigRevisions(ctx context.Context, transitions []ModelConfigRevisionTransition) ([]NodeModel, error) {
	if len(transitions) == 0 {
		return nil, errors.New("at least one model config revision transition is required")
	}
	for _, transition := range transitions {
		if err := validateRevisionWrite(transition.ModelName, transition.ConfigRevision, true); err != nil {
			return nil, err
		}
	}
	var quarantined []NodeModel
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, transition := range transitions {
			now := time.Now()
			state := ModelConfigState{ModelName: transition.ModelName, ConfigRevision: transition.ConfigRevision, CreatedAt: now, UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model_name"}}, DoUpdates: clause.Assignments(map[string]any{"config_revision": transition.ConfigRevision, "updated_at": now})}).Create(&state).Error; err != nil {
				return err
			}
			staleReplica := "model_name = ? AND state IN ? AND (config_revision IS NULL OR config_revision = '' OR config_revision <> ?)"
			activeStates := []string{"loaded", "loading", "staging"}
			var transitionQuarantined []NodeModel
			if err := tx.Where(staleReplica, transition.ModelName, activeStates, transition.ConfigRevision).Find(&transitionQuarantined).Error; err != nil {
				return err
			}
			if err := tx.Model(&NodeModel{}).Where(staleReplica, transition.ModelName, activeStates, transition.ConfigRevision).Updates(map[string]any{"state": "unloading", "cleanup_error": "", "cleanup_attempts": 0, "cleanup_next_retry_at": nil}).Error; err != nil {
				return err
			}
			for i := range transitionQuarantined {
				transitionQuarantined[i].State = "unloading"
				transitionQuarantined[i].CleanupError = ""
				transitionQuarantined[i].CleanupAttempts = 0
				transitionQuarantined[i].CleanupNextRetryAt = nil
			}
			quarantined = append(quarantined, transitionQuarantined...)
			if err := tx.Where("model_name = ? AND (config_revision IS NULL OR config_revision <> ?)", transition.ModelName, transition.ConfigRevision).Delete(&ModelLoadInfo{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return quarantined, nil
}

func (r *NodeRegistry) RecordModelCleanupFailure(ctx context.Context, nodeID, modelName string, replicaIndex int, cleanupErr string, nextRetry time.Time) error {
	return r.db.WithContext(ctx).Model(&NodeModel{}).Where("node_id = ? AND model_name = ? AND replica_index = ? AND state = ?", nodeID, modelName, replicaIndex, "unloading").Updates(map[string]any{"cleanup_error": cleanupErr, "cleanup_attempts": gorm.Expr("cleanup_attempts + 1"), "cleanup_next_retry_at": nextRetry}).Error
}

func (r *NodeRegistry) ListModelCleanupRetries(ctx context.Context, now time.Time, limit int) ([]NodeModel, error) {
	var models []NodeModel
	q := r.db.WithContext(ctx).Where("state = ? AND cleanup_next_retry_at IS NOT NULL AND cleanup_next_retry_at <= ?", "unloading", now).Order("cleanup_next_retry_at ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	err := q.Find(&models).Error
	return models, err
}

// ClaimModelCleanupRetries leases due quarantine rows in one transaction. The
// row locks prevent two frontends from sending the same exact-stop request,
// while SKIP LOCKED lets each frontend take different work without waiting.
func (r *NodeRegistry) ClaimModelCleanupRetries(ctx context.Context, now, leaseUntil time.Time, limit int) ([]NodeModel, error) {
	var models []NodeModel
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("state = ? AND (cleanup_next_retry_at IS NULL OR cleanup_next_retry_at <= ?)", "unloading", now).
			Order("cleanup_next_retry_at ASC")
		if limit > 0 {
			q = q.Limit(limit)
		}
		if err := q.Find(&models).Error; err != nil || len(models) == 0 {
			return err
		}
		ids := make([]string, len(models))
		for i := range models {
			ids[i] = models[i].ID
		}
		return tx.Model(&NodeModel{}).Where("id IN ?", ids).Update("cleanup_next_retry_at", leaseUntil).Error
	})
	return models, err
}

// RemoveClaimedModelCleanup deletes only the exact quarantine row that was
// stopped. A worker may re-register a replacement in the same logical slot
// while the stop request is in flight; matching the immutable row identity and
// stop inputs prevents cleanup from deleting that replacement.
func (r *NodeRegistry) RemoveClaimedModelCleanup(ctx context.Context, replica NodeModel) (bool, error) {
	result := r.db.WithContext(ctx).
		Where("id = ? AND node_id = ? AND model_name = ? AND replica_index = ? AND state = ? AND address = ? AND config_revision = ?",
			replica.ID, replica.NodeID, replica.ModelName, replica.ReplicaIndex, "unloading", replica.Address, replica.ConfigRevision).
		Delete(&NodeModel{})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	r.fireReplicaRemoved(replica.ModelName, replica.NodeID, replica.ReplicaIndex)
	return true, nil
}

// RemoveNodeModel removes a single replica of a model from a node.
// replicaIndex must match the row to delete; passing 0 for single-replica
// scheduling preserves historical behavior. Removing siblings requires
// separate calls per index — there is no "remove all replicas" shortcut here
// to keep the contract explicit (probeLoadedModels and scaleDownIdle iterate
// per-row and must not orphan healthy siblings).
func (r *NodeRegistry) RemoveNodeModel(ctx context.Context, nodeID, modelName string, replicaIndex int) error {
	// A load owner removes its own replica row inside the fence, so a stale
	// owner cannot delete the row of the attempt that replaced it.
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireLoadOwnershipFor(ctx, tx, true); err != nil {
			return err
		}
		return tx.Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
			Delete(&NodeModel{}).Error
	}); err != nil {
		return err
	}
	r.fireReplicaRemoved(modelName, nodeID, replicaIndex)
	return nil
}

// RemoveIdleNodeModel removes the replica row nm only while it is still the
// idle replica that a sweep read: loaded, no request in flight, and not used
// since nm.LastUsed. It reports whether it removed the row. A sweep unloads
// a replica only after this succeeds, so a request that took the replica
// after the sweep read it keeps its backend.
func (r *NodeRegistry) RemoveIdleNodeModel(ctx context.Context, nm NodeModel) (bool, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND state = ? AND in_flight = 0 AND last_used <= ?", nm.ID, "loaded", nm.LastUsed).
		Delete(&NodeModel{})
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	r.fireReplicaRemoved(nm.ModelName, nm.NodeID, nm.ReplicaIndex)
	return true, nil
}

// RemoveAllNodeModelReplicas removes every replica of modelName on nodeID.
// Used by callers (e.g. node deregistration, full backend stop) that genuinely
// want to clear all replicas, not just one.
func (r *NodeRegistry) RemoveAllNodeModelReplicas(ctx context.Context, nodeID, modelName string) error {
	if err := r.db.WithContext(ctx).Where("node_id = ? AND model_name = ?", nodeID, modelName).
		Delete(&NodeModel{}).Error; err != nil {
		return err
	}
	// Negative index signals "all replicas of (modelName, nodeID)".
	r.fireReplicaRemoved(modelName, nodeID, -1)
	return nil
}

// FindNodesWithModel returns nodes that have the given model loaded. A
// draining node counts: its replicas still run until they leave, so an unload
// or a file upgrade of the model must reach them too.
func (r *NodeRegistry) FindNodesWithModel(ctx context.Context, modelName string) ([]BackendNode, error) {
	var nodes []BackendNode
	if err := r.db.WithContext(ctx).Joins("JOIN node_models ON node_models.node_id = backend_nodes.id").
		Where("node_models.model_name = ? AND node_models.state = ? AND backend_nodes.status IN ?",
			modelName, "loaded", servingNodeStatuses).
		Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = node_models.model_name) OR node_models.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = node_models.model_name)").
		Order("node_models.in_flight ASC").
		Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("finding nodes with model %s: %w", modelName, err)
	}
	return nodes, nil
}

// RoutePreference biases FindAndLockNodeWithModel. PreferredNodeID +
// PreferredReplica, when set and the exact (node, replica) row is still
// loaded/healthy, is locked instead of the default ORDER BY pick. The caller
// (the prefix-cache router) has already applied the load guard, so the lock
// targets the EXACT replica it chose, not the least-loaded replica on the node.
// Nil preference => unchanged behavior.
type RoutePreference struct {
	PreferredNodeID  string
	PreferredReplica int
}

// FindAndLockNodeWithModel atomically finds the best loaded replica of the
// given model and increments its in-flight counter within a single
// transaction. The SELECT FOR UPDATE row lock prevents concurrent eviction
// from removing the NodeModel row between the find and increment operations,
// and serializes contending routers so concurrent picks distribute across
// replicas instead of all landing on the same row.
//
// **Policy:** the SQL ORDER BY below MUST mirror PickBestReplica
// (replicapicker.go). PickBestReplica is the canonical Go implementation of
// the same rule — the per-frontend rotating-replica cache (TODO, see
// pkg/model/loader.go) will eventually use it against in-memory snapshots so
// hot inference requests don't pay this DB round-trip. If you change the
// ordering here, change both sides; the TestFindAndLockNodeWithModelMirror
// spec ("agrees with PickBestReplica on a seeded dataset") fails fast if they
// drift.
//
// One deliberate difference: when a carrier weight source is set (distributed
// mode), the ORDER BY adds the carrier weight after in_flight, and puts a
// replica behind a data-limited relay last (see warmOrder). PickBestReplica has
// no such key. With no source the two agree exactly.
//
// When candidateNodeIDs is non-empty, only nodes in that set are considered.
// Pass nil (or empty) to consider any node. This lets callers pre-filter by
// NodeSelector so a cached replica on a now-excluded node isn't picked over a
// matching replica elsewhere — the selector-mismatch fall-through path used to
// trigger an eviction-busy loop when both sides had the model loaded.
func (r *NodeRegistry) FindAndLockNodeWithModel(ctx context.Context, modelName string, candidateNodeIDs []string, pref *RoutePreference) (*BackendNode, *NodeModel, error) {
	return r.findAndLockReplica(ctx, modelName, StatusHealthy, candidateNodeIDs, nil, pref, -1)
}

// FindAndLockDrainingReplica locks the least busy loaded replica of modelName
// on a draining node that matches selector. The router uses it when no
// healthy node has the model, and when the healthy replicas are busier than
// a draining one (inFlightBelow, the in-flight count of the least busy
// healthy replica; a negative value takes any replica). A draining node
// keeps serving the replicas it has until they leave, so a drain never
// leaves a model with no replica while a request waits.
func (r *NodeRegistry) FindAndLockDrainingReplica(ctx context.Context, modelName string, selector map[string]string, inFlightBelow int) (*BackendNode, *NodeModel, error) {
	return r.findAndLockReplica(ctx, modelName, StatusDraining, nil, selector, nil, inFlightBelow)
}

func (r *NodeRegistry) findAndLockReplica(ctx context.Context, modelName, nodeStatus string, candidateNodeIDs []string, selector map[string]string, pref *RoutePreference, inFlightBelow int) (*BackendNode, *NodeModel, error) {
	var nm NodeModel
	var node BackendNode

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the current model revision before selecting a replica. Revision
		// advancement takes this lock before quarantining replica rows too, so
		// an edit and a route claim have one ordering: either this transaction
		// reserves a replica before the edit, or it observes the new revision
		// and cannot reserve the old replica. A revision subquery alone is not
		// sufficient under READ COMMITTED because the state can change between
		// SELECT and the in-flight increment.
		var currentState ModelConfigState
		hasCurrentRevision := false
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("model_name = ?", modelName).First(&currentState).Error; err == nil {
			hasCurrentRevision = true
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// Mirror of PickBestReplica's policy (see replicapicker.go):
		//   1. in_flight ASC — least busy replica.
		//   2. last_used ASC — round-robin between equally-loaded replicas.
		//      Every successful pick refreshes last_used below, so the
		//      "oldest" tier naturally rotates through the candidate set.
		//      Without this tier, in_flight ties collapsed to "fattest GPU
		//      wins every time" and one node took nearly all the load.
		//   3. available_vram DESC — final tiebreaker for cold starts where
		//      last_used is identical across replicas.
		//
		// Filter on backend_nodes.status = healthy in the inner JOIN itself,
		// not only in the later node-fetch step. The previous version picked
		// a (node_id, replica) pair purely on node_models state, then bailed
		// out when the second query couldn't find a healthy node row — but
		// any concurrent reader of node_models could still pick the same
		// stale row in the same window, and other helpers that mirror this
		// JOIN need the same invariant. Belt-and-braces: status filter here
		// AND the status-checked node fetch below.
		base := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Joins("JOIN backend_nodes ON backend_nodes.id = node_models.node_id").
			Where("node_models.model_name = ? AND node_models.state = ? AND backend_nodes.status = ?",
				modelName, "loaded", nodeStatus).
			Scopes(onNodesMatching(selector))
		if hasCurrentRevision {
			base = base.Where("node_models.config_revision = ?", currentState.ConfigRevision)
		}
		if len(candidateNodeIDs) > 0 {
			base = base.Where("node_models.node_id IN ?", candidateNodeIDs)
		}
		if inFlightBelow >= 0 {
			base = base.Where("node_models.in_flight < ?", inFlightBelow)
		}

		picked := false
		if pref != nil && pref.PreferredNodeID != "" {
			// Lock the EXACT (node_id, replica_index) row the caller chose. The
			// caller (prefix-cache router) has already applied the load guard
			// per replica, so here we only require that exact replica still be
			// loaded+healthy. Fall through to the default ORDER BY when that
			// specific replica is not found/loaded.
			q := base.Session(&gorm.Session{}).
				Where("node_models.node_id = ? AND node_models.replica_index = ?", pref.PreferredNodeID, pref.PreferredReplica)
			if err := q.First(&nm).Error; err == nil {
				picked = true
			}
		}
		if !picked {
			if err := base.
				Scopes(func(q *gorm.DB) *gorm.DB { return q.Clauses(r.warmOrder(ctx)) }).
				First(&nm).Error; err != nil {
				return err
			}
		}

		if err := tx.Model(&nm).Updates(map[string]any{
			"in_flight": gorm.Expr("in_flight + 1"),
			"last_used": time.Now(),
		}).Error; err != nil {
			return err
		}

		if err := tx.Where("id = ? AND status = ?", nm.NodeID, nodeStatus).
			First(&node).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		return nil, nil, err
	}
	return &node, &nm, nil
}

// LoadedReplicaStats returns one ReplicaCandidate per loaded+healthy replica of
// modelName, carrying its current in-flight count. It is a read used by the
// prefix-cache router to apply the load guard when choosing a preferred node.
// When candidateNodeIDs is non-empty, only replicas on those nodes are
// returned; pass nil to consider any healthy node. The result is never nil;
// an empty slice means no loaded replica exists.
func (r *NodeRegistry) LoadedReplicaStats(ctx context.Context, modelName string, candidateNodeIDs []string) ([]ReplicaCandidate, error) {
	type row struct {
		NodeID        string
		Address       string
		ReplicaIndex  int
		InFlight      int
		LastUsed      time.Time
		AvailableVRAM uint64
		Weight        int
	}
	q := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Joins("JOIN backend_nodes ON backend_nodes.id = node_models.node_id").
		Where("node_models.model_name = ? AND node_models.state = ? AND backend_nodes.status = ?",
			modelName, "loaded", StatusHealthy)
	if len(candidateNodeIDs) > 0 {
		q = q.Where("node_models.node_id IN ?", candidateNodeIDs)
	}

	// Narrow to only the columns the sole consumer (router buildPreference)
	// reads: NodeID, InFlight and the node Weight. The other ReplicaCandidate fields stay at
	// their zero value, which the consumer does not read. This avoids the
	// JOIN-side available_vram fetch and the extra column transfer.
	var rows []row
	err := q.Select("node_models.node_id AS node_id, node_models.in_flight AS in_flight, backend_nodes.weight AS weight").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("loading replica stats for %s: %w", modelName, err)
	}

	out := make([]ReplicaCandidate, 0, len(rows))
	for _, rw := range rows {
		out = append(out, ReplicaCandidate(rw))
	}
	return out, nil
}

// TouchNodeModel updates the last_used timestamp for LRU tracking on a single
// replica row.
func (r *NodeRegistry) TouchNodeModel(ctx context.Context, nodeID, modelName string, replicaIndex int) {
	r.db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
		Update("last_used", time.Now())
}

// GetNodeModel returns the NodeModel record for a specific (node, model, replica_index) combination.
func (r *NodeRegistry) GetNodeModel(ctx context.Context, nodeID, modelName string, replicaIndex int) (*NodeModel, error) {
	var nm NodeModel
	err := r.db.WithContext(ctx).
		Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
		First(&nm).Error
	if err != nil {
		return nil, err
	}
	return &nm, nil
}

// CountReplicasOnNode returns how many replicas of modelName are currently
// recorded for nodeID (across all states). Used by NextFreeReplicaIndex and
// by capacity checks.
func (r *NodeRegistry) CountReplicasOnNode(ctx context.Context, nodeID, modelName string) (int, error) {
	var count int64
	if err := r.db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ? AND model_name = ? AND state <> ?", nodeID, modelName, "unloading").
		Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = node_models.model_name) OR node_models.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = node_models.model_name)").
		Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

// ErrNoFreeSlot is returned by NextFreeReplicaIndex when the node already has
// MaxReplicasPerModel replicas of this model and cannot host another.
var ErrNoFreeSlot = errors.New("no free replica slot on node")

// NextFreeReplicaIndex returns the lowest replica_index in [0, maxSlots) that
// is not currently occupied by a row for (nodeID, modelName). Returns
// ErrNoFreeSlot if every index is taken.
//
// Allocating the lowest free index (rather than always appending) keeps slot
// numbers compact across scale-down/scale-up cycles, which matches the worker
// supervisor's port-recycling behavior in core/cli/worker.go (freePorts).
func (r *NodeRegistry) NextFreeReplicaIndex(ctx context.Context, nodeID, modelName string, maxSlots int) (int, error) {
	if maxSlots <= 0 {
		return 0, ErrNoFreeSlot
	}
	var taken []int
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Where("node_models.node_id = ? AND node_models.model_name = ? AND node_models.state <> ?", nodeID, modelName, "unloading").
		Pluck("replica_index", &taken).Error; err != nil {
		return 0, err
	}
	occupied := make(map[int]struct{}, len(taken))
	for _, idx := range taken {
		occupied[idx] = struct{}{}
	}
	for idx := 0; idx < maxSlots; idx++ {
		if _, ok := occupied[idx]; !ok {
			return idx, nil
		}
	}
	return 0, ErrNoFreeSlot
}

// FindLeastLoadedNode returns the healthy node with the fewest in-flight requests.
func (r *NodeRegistry) FindLeastLoadedNode(ctx context.Context) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	var node BackendNode
	query := db.Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend)
	// Order by total in-flight across all models on the node
	subquery := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total_inflight").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	err := query.Joins("LEFT JOIN (?) AS load ON load.node_id = backend_nodes.id", subquery).
		Scopes(r.weightTail(ctx, weightedLoadOrder)).
		First(&node).Error
	if err != nil {
		return nil, fmt.Errorf("finding least loaded node: %w", err)
	}
	return &node, nil
}

// FindIdleNode returns a healthy node with zero in-flight requests and zero loaded models.
// Used by the scheduler to prefer truly idle nodes for new backend assignments.
func (r *NodeRegistry) FindIdleNode(ctx context.Context) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	var node BackendNode
	loadedModels := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id").
		Where("node_models.state = ?", "loaded").
		Group("node_id")
	err := db.Where("status = ? AND node_type = ? AND id NOT IN (?)", StatusHealthy, NodeTypeBackend, loadedModels).
		Scopes(r.weightTail(ctx, "backend_nodes.weight DESC, available_vram DESC")).
		First(&node).Error
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// IncrementInFlight atomically increments the in-flight counter on a single replica row.
func (r *NodeRegistry) IncrementInFlight(ctx context.Context, nodeID, modelName string, replicaIndex int) error {
	result := r.db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
		Updates(map[string]any{
			"in_flight": gorm.Expr("in_flight + 1"),
			"last_used": time.Now(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("node model %s/%s replica %d not found", nodeID, modelName, replicaIndex)
	}
	return nil
}

// DecrementInFlight atomically decrements the in-flight counter on a single replica row.
// Guarded by `in_flight > 0` so that double-decrements don't go negative.
func (r *NodeRegistry) DecrementInFlight(ctx context.Context, nodeID, modelName string, replicaIndex int) error {
	result := r.db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ? AND model_name = ? AND replica_index = ? AND in_flight > 0", nodeID, modelName, replicaIndex).
		UpdateColumn("in_flight", gorm.Expr("in_flight - 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		xlog.Warn("DecrementInFlight: no matching row or already zero", "node", nodeID, "model", modelName, "replica", replicaIndex)
	}
	return nil
}

// GetNodeModels returns all models loaded on a given node.
func (r *NodeRegistry) GetNodeModels(ctx context.Context, nodeID string) ([]NodeModel, error) {
	var models []NodeModel
	if err := r.db.WithContext(ctx).Where("node_id = ?", nodeID).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("getting models for node %s: %w", nodeID, err)
	}
	r.fillModelRates(models)
	return models, nil
}

// ListAllLoadedModels returns all models that are loaded on healthy nodes.
// Used by DistributedModelStore.Range() to discover models not in local cache.
func (r *NodeRegistry) ListAllLoadedModels(ctx context.Context) ([]NodeModel, error) {
	var models []NodeModel
	err := r.db.WithContext(ctx).Joins("JOIN backend_nodes ON backend_nodes.id = node_models.node_id").
		Where("node_models.state = ? AND backend_nodes.status = ?", "loaded", StatusHealthy).
		Where("NOT EXISTS (SELECT 1 FROM model_config_states WHERE model_config_states.model_name = node_models.model_name) OR node_models.config_revision = (SELECT config_revision FROM model_config_states WHERE model_config_states.model_name = node_models.model_name)").
		Find(&models).Error
	if err != nil {
		return nil, fmt.Errorf("listing all loaded models: %w", err)
	}
	r.fillModelRates(models)
	return models, nil
}

// FindNodeForModel returns the first healthy node that has the given model loaded.
// Returns the node and true if found, nil and false otherwise.
func (r *NodeRegistry) FindNodeForModel(ctx context.Context, modelName string) (*BackendNode, bool) {
	nodes, err := r.FindNodesWithModel(ctx, modelName)
	if err != nil || len(nodes) == 0 {
		return nil, false
	}
	return &nodes[0], true
}

// FindLRUModel returns the least-recently-used model on a node.
func (r *NodeRegistry) FindLRUModel(ctx context.Context, nodeID string, excludeModels []string) (*NodeModel, error) {
	var nm NodeModel
	q := currentModelRevision(r.db.WithContext(ctx)).Where("node_models.node_id = ? AND node_models.state = ? AND node_models.in_flight = 0", nodeID, "loaded")
	if len(excludeModels) > 0 {
		q = q.Where("node_models.model_name NOT IN ?", excludeModels)
	}
	err := q.Order("last_used ASC").First(&nm).Error
	if err != nil {
		return nil, fmt.Errorf("finding LRU model on node %s: %w", nodeID, err)
	}
	return &nm, nil
}

// FindGlobalLRUModelWithZeroInFlight returns the least-recently-used model
// across all healthy backend nodes that has zero in-flight requests.
// Used by the router for preemptive eviction when no node has free VRAM.
func (r *NodeRegistry) FindGlobalLRUModelWithZeroInFlight(ctx context.Context) (*NodeModel, error) {
	var nm NodeModel
	err := currentModelRevision(r.db.WithContext(ctx)).Joins("JOIN backend_nodes ON backend_nodes.id = node_models.node_id").
		Where("node_models.state = ? AND node_models.in_flight = 0 AND backend_nodes.status = ? AND backend_nodes.node_type = ?",
			"loaded", StatusHealthy, NodeTypeBackend).
		Order("node_models.last_used ASC").
		First(&nm).Error
	if err != nil {
		return nil, fmt.Errorf("no evictable model found: %w", err)
	}
	return &nm, nil
}

// --- NodeLabel operations ---

// SetNodeLabel upserts a single label on a node.
//
// A label change can change which models match a NodeSelector, so any
// scheduling cooldown flag is cleared as a side effect — the next reconciler
// tick will re-flag if the new label set still doesn't satisfy capacity.
func (r *NodeRegistry) SetNodeLabel(ctx context.Context, nodeID, key, value string) error {
	label := NodeLabel{
		ID:     uuid.New().String(),
		NodeID: nodeID,
		Key:    key,
		Value:  value,
	}
	if err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}, {Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).
		Create(&label).Error; err != nil {
		return err
	}
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags on SetNodeLabel", "error", err)
	}
	return nil
}

// SetNodeLabels replaces all labels for a node with the given map.
func (r *NodeRegistry) SetNodeLabels(ctx context.Context, nodeID string, labels map[string]string) error {
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("node_id = ?", nodeID).Delete(&NodeLabel{}).Error; err != nil {
			return err
		}
		for k, v := range labels {
			label := NodeLabel{ID: uuid.New().String(), NodeID: nodeID, Key: k, Value: v}
			if err := tx.Create(&label).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags on SetNodeLabels", "error", err)
	}
	return nil
}

// RemoveNodeLabel removes a single label from a node.
func (r *NodeRegistry) RemoveNodeLabel(ctx context.Context, nodeID, key string) error {
	if err := r.db.WithContext(ctx).Where("node_id = ? AND key = ?", nodeID, key).Delete(&NodeLabel{}).Error; err != nil {
		return err
	}
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags on RemoveNodeLabel", "error", err)
	}
	return nil
}

// GetNodeLabels returns all labels for a node.
func (r *NodeRegistry) GetNodeLabels(ctx context.Context, nodeID string) ([]NodeLabel, error) {
	var labels []NodeLabel
	err := r.db.WithContext(ctx).Where("node_id = ?", nodeID).Find(&labels).Error
	return labels, err
}

// GetAllNodeLabelsMap returns all labels grouped by node ID.
func (r *NodeRegistry) GetAllNodeLabelsMap(ctx context.Context) (map[string]map[string]string, error) {
	var labels []NodeLabel
	if err := r.db.WithContext(ctx).Find(&labels).Error; err != nil {
		return nil, err
	}
	result := make(map[string]map[string]string)
	for _, l := range labels {
		if result[l.NodeID] == nil {
			result[l.NodeID] = make(map[string]string)
		}
		result[l.NodeID][l.Key] = l.Value
	}
	return result, nil
}

// LabelValuesOfHealthy returns the distinct values of the label key on the
// healthy nodes of nodeType that carry every label of selector. It reads only
// those rows, so a caller on a hot path does not load the whole label table.
func (r *NodeRegistry) LabelValuesOfHealthy(ctx context.Context, nodeType string, selector map[string]string, key string) ([]string, error) {
	db := r.db.WithContext(ctx).Model(&NodeLabel{}).
		Joins("JOIN backend_nodes ON backend_nodes.id = node_labels.node_id").
		Where("node_labels.key = ? AND node_labels.value <> '' AND backend_nodes.status = ? AND backend_nodes.node_type = ?", key, StatusHealthy, nodeType)
	for k, v := range selector {
		db = db.Where("EXISTS (SELECT 1 FROM node_labels AS s WHERE s.node_id = node_labels.node_id AND s.key = ? AND s.value = ?)", k, v)
	}
	var values []string
	err := db.Distinct().Pluck("node_labels.value", &values).Error
	return values, err
}

// --- Selector-based queries ---

// FindNodesBySelector returns healthy backend nodes matching ALL key-value pairs in the selector.
func (r *NodeRegistry) FindNodesBySelector(ctx context.Context, selector map[string]string) ([]BackendNode, error) {
	if len(selector) == 0 {
		// Empty selector matches all healthy backend nodes
		var nodes []BackendNode
		err := r.db.WithContext(ctx).Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend).Find(&nodes).Error
		return nodes, err
	}

	db := r.db.WithContext(ctx).Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend)
	for k, v := range selector {
		db = db.Where("EXISTS (SELECT 1 FROM node_labels WHERE node_labels.node_id = backend_nodes.id AND node_labels.key = ? AND node_labels.value = ?)", k, v)
	}

	var nodes []BackendNode
	err := db.Find(&nodes).Error
	return nodes, err
}

// FindNodeWithVRAMFromSet is like FindNodeWithVRAM but restricted to the given node IDs.
func (r *NodeRegistry) FindNodeWithVRAMFromSet(ctx context.Context, minBytes uint64, nodeIDs []string) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	loadedModels := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	subquery := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total_inflight").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	// Try idle nodes with enough effectively-free VRAM first.
	var node BackendNode
	err := db.Where("status = ? AND node_type = ? AND (available_vram - reserved_vram - headroom_vram) >= ? AND id NOT IN (?) AND id IN ?",
		StatusHealthy, NodeTypeBackend, minBytes, loadedModels, nodeIDs).
		Scopes(r.weightTail(ctx, "(available_vram - reserved_vram) DESC")).
		First(&node).Error
	if err == nil {
		return &node, nil
	}

	// Fall back to least-loaded nodes with enough effectively-free VRAM
	err = db.Where("status = ? AND node_type = ? AND (available_vram - reserved_vram - headroom_vram) >= ? AND backend_nodes.id IN ?",
		StatusHealthy, NodeTypeBackend, minBytes, nodeIDs).
		Joins("LEFT JOIN (?) AS load ON load.node_id = backend_nodes.id", subquery).
		Scopes(r.weightTail(ctx, "COALESCE(load.total_inflight, 0) ASC, (backend_nodes.available_vram - backend_nodes.reserved_vram) DESC")).
		First(&node).Error
	if err != nil {
		return nil, fmt.Errorf("no healthy nodes in set with %d bytes available VRAM: %w", minBytes, err)
	}
	return &node, nil
}

// FindIdleNodeFromSet is like FindIdleNode but restricted to the given node IDs.
func (r *NodeRegistry) FindIdleNodeFromSet(ctx context.Context, nodeIDs []string) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	var node BackendNode
	loadedModels := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id").
		Where("node_models.state = ?", "loaded").
		Group("node_id")
	err := db.Where("status = ? AND node_type = ? AND id NOT IN (?) AND id IN ?", StatusHealthy, NodeTypeBackend, loadedModels, nodeIDs).
		Scopes(r.weightTail(ctx, "backend_nodes.weight DESC, available_vram DESC")).
		First(&node).Error
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// FindLeastLoadedNodeFromSet is like FindLeastLoadedNode but restricted to the given node IDs.
func (r *NodeRegistry) FindLeastLoadedNodeFromSet(ctx context.Context, nodeIDs []string) (*BackendNode, error) {
	db := r.db.WithContext(ctx)

	var node BackendNode
	query := db.Where("status = ? AND node_type = ? AND backend_nodes.id IN ?", StatusHealthy, NodeTypeBackend, nodeIDs)
	// Order by total in-flight across all models on the node
	subquery := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total_inflight").
		Where("node_models.state = ?", "loaded").
		Group("node_id")

	err := query.Joins("LEFT JOIN (?) AS load ON load.node_id = backend_nodes.id", subquery).
		Scopes(r.weightTail(ctx, weightedLoadOrder)).
		First(&node).Error
	if err != nil {
		return nil, fmt.Errorf("finding least loaded node in set: %w", err)
	}
	return &node, nil
}

// --- ModelSchedulingConfig operations ---

// SetModelScheduling creates or updates a scheduling config for a model.
func (r *NodeRegistry) SetModelScheduling(ctx context.Context, config *ModelSchedulingConfig) error {
	if config.ID == "" {
		config.ID = uuid.New().String()
	}
	r.applyTarget(config)
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "model_name"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"node_selector", "min_replicas", "max_replicas", "spread_all",
				"route_policy", "balance_abs_threshold", "balance_rel_threshold", "min_prefix_match",
				"routing_scorer_weights", "upgrade_strategy", "target_model", "updated_at",
			}),
		}).
		Create(config).Error
}

// SeedModelScheduling authoritatively applies a batch of scheduling configs at
// startup. Each config is upserted (full-replace on model_name), overwriting any
// prior row for that model. Models not present in configs are left untouched.
func (r *NodeRegistry) SeedModelScheduling(ctx context.Context, configs []ModelSchedulingConfig) error {
	for i := range configs {
		if err := r.SetModelScheduling(ctx, &configs[i]); err != nil {
			return fmt.Errorf("seeding scheduling config for model %q: %w", configs[i].ModelName, err)
		}
		xlog.Info("Seeded model scheduling config", "model", configs[i].ModelName,
			"spread_all", configs[i].SpreadAll, "min", configs[i].MinReplicas, "max", configs[i].MaxReplicas)
	}
	return nil
}

// GetModelScheduling returns the scheduling config for a model, or nil if none exists.
func (r *NodeRegistry) GetModelScheduling(ctx context.Context, modelName string) (*ModelSchedulingConfig, error) {
	var config ModelSchedulingConfig
	err := r.db.WithContext(ctx).Where("model_name = ?", modelName).First(&config).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.applyTarget(&config)
	return &config, nil
}

// ListModelSchedulings returns all scheduling configs.
func (r *NodeRegistry) ListModelSchedulings(ctx context.Context) ([]ModelSchedulingConfig, error) {
	var configs []ModelSchedulingConfig
	err := r.db.WithContext(ctx).Order("model_name ASC").Find(&configs).Error
	for i := range configs {
		r.applyTarget(&configs[i])
	}
	markShadowed(configs)
	return configs, err
}

// ListAutoScalingConfigs returns the scheduling configs where auto-scaling is
// enabled, leaving out every rule that another rule overrides (see
// markShadowed). The replica reconciler acts on these, so a rule whose alias
// this frontend resolves from an outdated config keeps the stored target
// instead (see applyCurrentTarget).
//
// Every rule is read, not only the auto-scaling ones, because a rule without
// replica bounds can still govern a model: the router places that model by it
// alone, so an alias rule it overrides must not scale the model elsewhere.
func (r *NodeRegistry) ListAutoScalingConfigs(ctx context.Context) ([]ModelSchedulingConfig, error) {
	var configs []ModelSchedulingConfig
	if err := r.db.WithContext(ctx).Find(&configs).Error; err != nil {
		return nil, err
	}
	for i := range configs {
		r.applyCurrentTarget(ctx, &configs[i])
	}
	markShadowed(configs)
	return slices.DeleteFunc(configs, func(cfg ModelSchedulingConfig) bool {
		return cfg.Shadowed || (cfg.MinReplicas <= 0 && cfg.MaxReplicas <= 0 && !cfg.SpreadAll)
	}), nil
}

// DeleteModelScheduling removes a scheduling config by model name.
func (r *NodeRegistry) DeleteModelScheduling(ctx context.Context, modelName string) error {
	return r.db.WithContext(ctx).Where("model_name = ?", modelName).Delete(&ModelSchedulingConfig{}).Error
}

// CountLoadedReplicas returns the number of loaded replicas for a model.
func (r *NodeRegistry) CountLoadedReplicas(ctx context.Context, modelName string) (int64, error) {
	return r.CountLoadedReplicasMatching(ctx, modelName, nil)
}

// CountLoadedReplicasMatching returns the number of loaded replicas for a
// model on nodes whose labels match selector. An empty selector matches every
// node. Unlike FindNodesBySelector it does not look at node health, so a
// replica on a node that briefly misses a heartbeat still counts.
func (r *NodeRegistry) CountLoadedReplicasMatching(ctx context.Context, modelName string, selector map[string]string) (int64, error) {
	var count int64
	err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Scopes(onNodesMatching(selector)).
		Where("node_models.model_name = ? AND node_models.state = ?", modelName, "loaded").
		Count(&count).Error
	return count, err
}

// onNodesMatching limits a node_models query to rows on nodes whose labels
// match selector. An empty selector leaves the query unchanged.
func onNodesMatching(selector map[string]string) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		for k, v := range selector {
			db = db.Where("EXISTS (SELECT 1 FROM node_labels WHERE node_labels.node_id = node_models.node_id AND node_labels.key = ? AND node_labels.value = ?)", k, v)
		}
		return db
	}
}

// FindNodesWithFreeSlot returns healthy backend nodes that have at least one
// free replica slot for modelName (i.e. count(node_models.*) for this model
// is strictly less than the node's MaxReplicasPerModel cap). When
// candidateNodeIDs is non-empty, only those nodes are considered.
//
// This is the candidate-pool used by SmartRouter.scheduleNewModel — without
// it, the scheduler would happily pick the same node for replica #2 even
// when that node already hosts replica #1, re-creating the original flap.
func (r *NodeRegistry) FindNodesWithFreeSlot(ctx context.Context, modelName string, candidateNodeIDs []string) ([]BackendNode, error) {
	q := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend)
	if len(candidateNodeIDs) > 0 {
		q = q.Where("id IN ?", candidateNodeIDs)
	}
	// Subquery: per-node count of loaded+loading replicas of this model.
	// We count any non-removed row (state != deleted) so a load in progress
	// counts against the cap and a second concurrent scale-up can't overshoot.
	subq := currentModelRevision(r.db.Model(&NodeModel{})).
		Select("node_id, COUNT(*) as cnt").
		Where("node_models.model_name = ? AND node_models.state <> ?", modelName, "unloading").
		Group("node_id")

	var out []BackendNode
	err := q.Joins("LEFT JOIN (?) AS rc ON rc.node_id = backend_nodes.id", subq).
		Where("COALESCE(rc.cnt, 0) < backend_nodes.max_replicas_per_model").
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("finding nodes with free slot for %s: %w", modelName, err)
	}
	return out, nil
}

// ClusterCapacityForModel returns the total free replica capacity for
// modelName across the candidate node set: Σ (max_replicas_per_model −
// current_replicas[n,m]). When candidateNodeIDs is empty all healthy backend
// nodes are considered.
//
// The model limit of a node (max_active_backends of its memory policy) caps
// what it can take. With model swap off the node can take only its free
// model slots (CountNodeReplicas); with swap on it can unload other models,
// so it can take up to the limit minus the replicas of this model it holds.
//
// The reconciler uses this to bound MinReplicas at what the cluster can
// actually host, preventing the "scale-up forever" loop from #9XXX where a
// MinReplicas=2 with one worker × one slot churned the model every 30s.
func (r *NodeRegistry) ClusterCapacityForModel(ctx context.Context, modelName string, candidateNodeIDs []string) (int, error) {
	q := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend)
	if len(candidateNodeIDs) > 0 {
		q = q.Where("id IN ?", candidateNodeIDs)
	}
	var nodes []BackendNode
	if err := q.Find(&nodes).Error; err != nil {
		return 0, fmt.Errorf("computing cluster capacity for %s: %w", modelName, err)
	}
	var counts []struct {
		NodeID string
		Cnt    int
	}
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Select("node_id, COUNT(*) as cnt").
		Where("node_models.model_name = ? AND node_models.state <> ?", modelName, "unloading").
		Group("node_id").
		Scan(&counts).Error; err != nil {
		return 0, fmt.Errorf("computing cluster capacity for %s: %w", modelName, err)
	}
	held := make(map[string]int, len(counts))
	for _, c := range counts {
		held[c.NodeID] = c.Cnt
	}
	total := 0
	for i := range nodes {
		n := &nodes[i]
		free := n.MaxReplicasPerModel - held[n.ID]
		if pol := r.NodePolicy(n); pol.MaxActiveBackends > 0 && free > 0 {
			limitFree := pol.MaxActiveBackends - held[n.ID]
			if !pol.ModelSwap {
				used, err := r.CountNodeReplicas(ctx, n.ID, modelName)
				if err != nil {
					return 0, fmt.Errorf("computing cluster capacity for %s: %w", modelName, err)
				}
				limitFree = pol.MaxActiveBackends - used
			}
			free = min(free, limitFree)
		}
		if free > 0 {
			total += free
		}
	}
	return total, nil
}

// BumpUnsatisfiableTicks increments the per-config hysteresis counter when
// the reconciler tries to scale up but cluster capacity is exhausted.
// Returns the new value.
func (r *NodeRegistry) BumpUnsatisfiableTicks(ctx context.Context, modelName string) (int, error) {
	res := r.db.WithContext(ctx).Model(&ModelSchedulingConfig{}).
		Where("model_name = ?", modelName).
		UpdateColumn("unsatisfiable_ticks", gorm.Expr("unsatisfiable_ticks + 1"))
	if res.Error != nil {
		return 0, res.Error
	}
	var cfg ModelSchedulingConfig
	if err := r.db.WithContext(ctx).Where("model_name = ?", modelName).First(&cfg).Error; err != nil {
		return 0, err
	}
	return cfg.UnsatisfiableTicks, nil
}

// MarkUnsatisfiable sets UnsatisfiableUntil to a future time, so the
// reconciler skips scale-up attempts for this model until the cooldown
// expires (or a cluster event clears the flag — see ClearAllUnsatisfiable).
func (r *NodeRegistry) MarkUnsatisfiable(ctx context.Context, modelName string, until time.Time) error {
	return r.db.WithContext(ctx).Model(&ModelSchedulingConfig{}).
		Where("model_name = ?", modelName).
		Update("unsatisfiable_until", until).Error
}

// ClearUnsatisfiable resets both the cooldown timestamp and the hysteresis
// counter for a single model. Called on a successful scale-up so the next
// transient capacity dip starts the hysteresis from zero.
func (r *NodeRegistry) ClearUnsatisfiable(ctx context.Context, modelName string) error {
	return r.db.WithContext(ctx).Model(&ModelSchedulingConfig{}).
		Where("model_name = ?", modelName).
		Updates(map[string]any{
			"unsatisfiable_until": gorm.Expr("NULL"),
			"unsatisfiable_ticks": 0,
		}).Error
}

// UpdateMaxReplicasPerModel sets a node's per-model replica cap as an admin
// override (sticky across worker restarts) and refreshes the mirrored
// `node.replica-slots` auto-label so selectors reflect the new value.
// Capacity may have just changed, so cooldown flags are cleared too — the
// next reconciler tick will re-flag if still unsatisfiable.
//
// The override is preserved on worker re-registration (see Register). To
// hand control back to the worker flag, call ResetMaxReplicasPerModel.
func (r *NodeRegistry) UpdateMaxReplicasPerModel(ctx context.Context, nodeID string, n int) error {
	if n < 1 {
		return fmt.Errorf("max_replicas_per_model must be >= 1, got %d", n)
	}
	res := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ?", nodeID).
		Updates(map[string]any{
			ColMaxReplicasPerModel:                n,
			"max_replicas_per_model_manually_set": true,
		})
	if res.Error != nil {
		return fmt.Errorf("updating max_replicas_per_model on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	// Keep the auto-label in sync so existing AND-selectors keep matching.
	if err := r.SetNodeLabel(ctx, nodeID, "node.replica-slots", fmt.Sprintf("%d", n)); err != nil {
		xlog.Warn("Failed to refresh node.replica-slots label", "node", nodeID, "error", err)
	}
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable scheduling flags after capacity update", "error", err)
	}
	return nil
}

// ResetMaxReplicasPerModel clears the admin override flag so the next worker
// re-registration is allowed to update the value again. The current value is
// left in place — the worker will overwrite it on its next register call.
//
// This is the "Reset to worker default" affordance in the UI: it doesn't
// require knowing what the worker flag is set to (the worker tells us on
// re-register), it just hands ownership back.
func (r *NodeRegistry) ResetMaxReplicasPerModel(ctx context.Context, nodeID string) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ?", nodeID).
		Update("max_replicas_per_model_manually_set", false)
	if res.Error != nil {
		return fmt.Errorf("clearing max_replicas_per_model override on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// SetNodeWeight stores an admin-set routing weight (>= 1) as a sticky override.
// It takes effect on the next routing decision: every weighted ordering reads
// backend_nodes.weight from the database per pick. Re-registration keeps it.
func (r *NodeRegistry) SetNodeWeight(ctx context.Context, nodeID string, weight int) error {
	if weight < 1 {
		return fmt.Errorf("node weight must be >= 1, got %d", weight)
	}
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"weight": weight, "weight_manually_set": true})
	if res.Error != nil {
		return fmt.Errorf("updating weight on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// ResetNodeWeight drops the admin override and restores the default weight
// now; the worker's LOCALAI_NODE_WEIGHT applies again at its next registration.
func (r *NodeRegistry) ResetNodeWeight(ctx context.Context, nodeID string) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"weight": DefaultNodeWeight, "weight_manually_set": false})
	if res.Error != nil {
		return fmt.Errorf("resetting weight on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// SetSplitServer declares a node a split server, or clears the declaration,
// as the admin's choice: a re-registration keeps it until ResetSplitServer.
func (r *NodeRegistry) SetSplitServer(ctx context.Context, nodeID string, on bool) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"split_server": on, "split_server_manually_set": true})
	if res.Error != nil {
		return fmt.Errorf("updating the split server declaration of %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// ResetSplitServer hands the split server declaration back to the start flag
// of the worker: the next registration sets it. The current value stays.
func (r *NodeRegistry) ResetSplitServer(ctx context.Context, nodeID string) error {
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Update("split_server_manually_set", false)
	if res.Error != nil {
		return fmt.Errorf("resetting the split server declaration of %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// UpdateVRAMBudget sets a node's VRAM allocation cap as a sticky admin override.
// It resolves the budget against the node's raw TotalVRAM, stores the ceiling,
// and immediately re-caps available_vram so the scheduler reflects the change
// before the next heartbeat. Empty budget clears the cap. The override survives
// worker re-registration (see Register); to hand control back to the worker,
// call ResetVRAMBudget.
func (r *NodeRegistry) UpdateVRAMBudget(ctx context.Context, nodeID, budget string) error {
	node, err := r.Get(ctx, nodeID)
	if err != nil {
		return err
	}
	ceiling := r.resolveVRAMBudgetBytes(budget, node.TotalVRAM)
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{
			ColVRAMBudget:              budget,
			ColVRAMBudgetBytes:         ceiling,
			"vram_budget_manually_set": true,
			ColAvailableVRAM:           capAvailable(uncapAvailable(node.AvailableVRAM, node.VRAMBudgetBytes, node.TotalVRAM), ceiling, node.TotalVRAM),
		})
	if res.Error != nil {
		return fmt.Errorf("updating vram_budget on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	// Capping available_vram may have freed or constrained capacity; wake any
	// configs the reconciler put in cooldown so the next tick re-evaluates.
	if err := r.ClearAllUnsatisfiable(ctx); err != nil {
		xlog.Warn("Failed to clear unsatisfiable flags after vram budget change", "error", err)
	}
	return nil
}

// ResetVRAMBudget clears the admin override and the resolved ceiling, handing
// budget control back to the worker's reported budget on next register.
func (r *NodeRegistry) ResetVRAMBudget(ctx context.Context, nodeID string) error {
	node, err := r.Get(ctx, nodeID)
	if err != nil {
		return err
	}
	// The worker's budget, else the cluster default, applies again.
	budget := r.effectiveVRAMBudget(&BackendNode{LimitsWorker: node.LimitsWorker})
	ceiling := r.resolveVRAMBudgetBytes(budget, node.TotalVRAM)
	res := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{
			ColVRAMBudget:              budget,
			ColVRAMBudgetBytes:         ceiling,
			ColAvailableVRAM:           capAvailable(uncapAvailable(node.AvailableVRAM, node.VRAMBudgetBytes, node.TotalVRAM), ceiling, node.TotalVRAM),
			"vram_budget_manually_set": false,
		})
	if res.Error != nil {
		return fmt.Errorf("clearing vram_budget on %s: %w", nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return nil
}

// ClearAllUnsatisfiable clears the cooldown flag on every scheduling config.
// Called from cluster-events that could plausibly increase capacity (new
// node registers, node approves pending→healthy, node labels change,
// MaxReplicasPerModel changes). The reconciler's own loop will re-flag any
// config whose target is still unsatisfiable, so over-clearing is cheap and
// correct.
func (r *NodeRegistry) ClearAllUnsatisfiable(ctx context.Context) error {
	return r.db.WithContext(ctx).Model(&ModelSchedulingConfig{}).
		Where("unsatisfiable_until IS NOT NULL OR unsatisfiable_ticks > 0").
		Updates(map[string]any{
			"unsatisfiable_until": gorm.Expr("NULL"),
			"unsatisfiable_ticks": 0,
		}).Error
}

// --- Composite queries ---

// ListWithExtras returns all nodes with model counts and labels.
func (r *NodeRegistry) ListWithExtras(ctx context.Context) ([]NodeWithExtras, error) {
	// Get all nodes
	var nodes []BackendNode
	if err := r.db.WithContext(ctx).Order("name ASC").Find(&nodes).Error; err != nil {
		return nil, err
	}

	// Get model counts per node
	type modelCount struct {
		NodeID string
		Count  int
	}
	var counts []modelCount
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Select("node_id, COUNT(*) as count").
		Where("node_models.state = ?", "loaded").
		Group("node_id").
		Find(&counts).Error; err != nil {
		xlog.Warn("ListWithExtras: failed to get model counts", "error", err)
	}

	countMap := make(map[string]int)
	for _, c := range counts {
		countMap[c.NodeID] = c.Count
	}

	// Get in-flight counts per node
	type inFlightCount struct {
		NodeID string
		Total  int
	}
	var inFlights []inFlightCount
	if err := currentModelRevision(r.db.WithContext(ctx).Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total").
		Where("node_models.state = ?", "loaded").
		Group("node_id").
		Find(&inFlights).Error; err != nil {
		xlog.Warn("ListWithExtras: failed to get in-flight counts", "error", err)
	}

	inFlightMap := make(map[string]int)
	for _, f := range inFlights {
		inFlightMap[f.NodeID] = f.Total
	}

	// Get all labels
	labelsMap, err := r.GetAllNodeLabelsMap(ctx)
	if err != nil {
		xlog.Warn("ListWithExtras: failed to get labels", "error", err)
	}

	// Build result
	result := make([]NodeWithExtras, len(nodes))
	splitCapacity := r.splitCapacitiesForNodes(ctx, nodes)
	for i, n := range nodes {
		result[i] = NodeWithExtras{
			BackendNode:     n,
			ModelCount:      countMap[n.ID],
			InFlightCount:   inFlightMap[n.ID],
			Labels:          labelsMap[n.ID],
			LoadHistory:     r.loadHist.snapshot(n.ID),
			Telemetry:       r.Telemetry().LiveTelemetry(n.ID),
			LeavingReplicas: leavingReplicas(n.Status, countMap[n.ID]),
			MemoryEviction:  r.memoryEvictionOf(&nodes[i]),
			SplitCapacity:   splitCapacity[n.ID],
		}
	}
	return result, nil
}

// ApplyAutoLabels sets automatic labels based on node hardware info.
func (r *NodeRegistry) ApplyAutoLabels(ctx context.Context, nodeID string, node *BackendNode) {
	if node.GPUVendor != "" {
		_ = r.SetNodeLabel(ctx, nodeID, "gpu.vendor", node.GPUVendor)
	}
	if node.TotalVRAM > 0 {
		gb := node.TotalVRAM / (1024 * 1024 * 1024)
		var bucket string
		switch {
		case gb >= 80:
			bucket = "80GB+"
		case gb >= 48:
			bucket = "48GB"
		case gb >= 24:
			bucket = "24GB"
		case gb >= 16:
			bucket = "16GB"
		case gb >= 8:
			bucket = "8GB"
		default:
			bucket = fmt.Sprintf("%dGB", gb)
		}
		_ = r.SetNodeLabel(ctx, nodeID, "gpu.vram", bucket)
	}
	if node.Name != "" {
		_ = r.SetNodeLabel(ctx, nodeID, "node.name", node.Name)
	}
	// Mirror the typed MaxReplicasPerModel field as a label so the existing
	// AND-selector machinery in ModelSchedulingConfig can target high-capacity
	// nodes (e.g. {"node.replica-slots": "4"}). Always set it (default 1) so
	// selectors don't have to special-case missing labels.
	slots := node.MaxReplicasPerModel
	if slots < 1 {
		slots = 1
	}
	_ = r.SetNodeLabel(ctx, nodeID, "node.replica-slots", fmt.Sprintf("%d", slots))
}

// UpsertPendingBackendOp records or refreshes a pending backend operation for
// a node. If a row already exists for (nodeID, backend, op) we keep its
// Attempts/LastError but reset NextRetryAt to now, so reissuing the same
// delete/upgrade nudges it to the front of the queue instead of stacking a
// duplicate intent.
func (r *NodeRegistry) UpsertPendingBackendOp(ctx context.Context, nodeID, backend, op string, galleries []byte) error {
	row := PendingBackendOp{
		NodeID:      nodeID,
		Backend:     backend,
		Op:          op,
		Galleries:   galleries,
		NextRetryAt: time.Now(),
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}, {Name: "backend"}, {Name: "op"}},
		DoUpdates: clause.AssignmentColumns([]string{"galleries", "next_retry_at"}),
	}).Create(&row).Error
}

// ListDuePendingBackendOps returns queued ops whose NextRetryAt has passed
// AND whose node is currently healthy. The reconciler drains this list; we
// filter by node status in the query so a tick doesn't hammer NATS for
// nodes that obviously can't answer.
func (r *NodeRegistry) ListDuePendingBackendOps(ctx context.Context) ([]PendingBackendOp, error) {
	var ops []PendingBackendOp
	err := r.db.WithContext(ctx).
		Joins("JOIN backend_nodes ON backend_nodes.id = pending_backend_ops.node_id").
		Where("pending_backend_ops.next_retry_at <= ? AND backend_nodes.status = ?", time.Now(), StatusHealthy).
		Order("pending_backend_ops.next_retry_at ASC").
		Find(&ops).Error
	if err != nil {
		return nil, fmt.Errorf("listing due pending backend ops: %w", err)
	}
	return ops, nil
}

// ListPendingBackendOps returns every queued row (for the UI "pending on N
// nodes" chip and the pre-delete ConfirmDialog).
func (r *NodeRegistry) ListPendingBackendOps(ctx context.Context) ([]PendingBackendOp, error) {
	var ops []PendingBackendOp
	if err := r.db.WithContext(ctx).Order("backend ASC, created_at ASC").Find(&ops).Error; err != nil {
		return nil, fmt.Errorf("listing pending backend ops: %w", err)
	}
	return ops, nil
}

// DeletePendingBackendOp removes a queue row — called after the op succeeds.
func (r *NodeRegistry) DeletePendingBackendOp(ctx context.Context, id uint) error {
	if err := r.db.WithContext(ctx).Delete(&PendingBackendOp{}, id).Error; err != nil {
		return fmt.Errorf("deleting pending backend op %d: %w", id, err)
	}
	return nil
}

// DeleteStalePendingBackendOps garbage-collects pending backend ops whose target
// node can never drain them. ListDuePendingBackendOps only returns rows behind a
// StatusHealthy node, so ops behind a node that went offline or draining are
// otherwise never retried, aged out, or deleted — they leak forever and keep the
// UI operation spinning. Draining nodes are cleared immediately (an explicit
// admin action; their model rows are already purged). Offline nodes are cleared
// only once their last heartbeat is older than `grace`, so a brief heartbeat blip
// does not nuke an install that is still legitimately in flight. Returns the
// number of rows deleted.
func (r *NodeRegistry) DeleteStalePendingBackendOps(ctx context.Context, grace time.Duration) (int64, error) {
	cutoff := time.Now().Add(-grace)
	// Draining nodes are cleared immediately (admin action; model rows already
	// purged). Offline AND unhealthy nodes are cleared only once their heartbeat
	// is older than the grace window: a node marked unhealthy on an
	// ErrNoRoute never transitions to offline (health.go skips re-marking
	// it), so without including unhealthy here its ops would leak exactly like
	// the offline case. A node with a fresh heartbeat (last_heartbeat > cutoff)
	// is recovering and keeps its op for retry.
	res := r.db.WithContext(ctx).
		Where(`node_id IN (SELECT id FROM backend_nodes WHERE status = ?)
			OR node_id IN (SELECT id FROM backend_nodes WHERE status IN ? AND last_heartbeat <= ?)`,
			StatusDraining, []string{StatusOffline, StatusUnhealthy}, cutoff).
		Delete(&PendingBackendOp{})
	if res.Error != nil {
		return 0, fmt.Errorf("deleting stale pending backend ops: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		xlog.Info("Cleared pending backend ops behind non-healthy nodes", "deleted", res.RowsAffected)
	}
	return res.RowsAffected, nil
}

// RecordPendingBackendOpFailure bumps Attempts, captures the error, and
// pushes NextRetryAt out with exponential backoff capped at 15 minutes.
func (r *NodeRegistry) RecordPendingBackendOpFailure(ctx context.Context, id uint, errMsg string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row PendingBackendOp
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		row.Attempts++
		row.LastError = errMsg
		row.NextRetryAt = time.Now().Add(backoffForAttempt(row.Attempts))
		return tx.Save(&row).Error
	})
}

// RecordPendingBackendOpInFlight is the "soft failure" cousin of
// RecordPendingBackendOpFailure. Used when a NATS install round-trip timed
// out but the worker is still installing in the background. Stores the
// message in LastError and pushes NextRetryAt out by `retryDelay` (typically
// the install timeout) so the reconciler does not immediately re-fire
// another install while the worker is still busy.
//
// Attempts is intentionally NOT incremented: an in-flight timeout is not a
// failed attempt, it is a still-in-progress one. Incrementing it would let a
// genuinely-progressing slow install (e.g. 30 GB CUDA image on Wi-Fi) trip
// the maxPendingBackendOpAttempts cap in the reconciler and dead-letter the
// row while the worker is still legitimately working.
func (r *NodeRegistry) RecordPendingBackendOpInFlight(ctx context.Context, id uint, lastError string, retryDelay time.Duration) error {
	return r.db.WithContext(ctx).Model(&PendingBackendOp{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"last_error":    lastError,
			"next_retry_at": time.Now().Add(retryDelay),
		}).Error
}

// backoffForAttempt is exponential from 30s doubling up to a 15m cap. The
// reconciler tick is 30s so anything shorter would just re-fire immediately.
func backoffForAttempt(attempts int) time.Duration {
	const cap = 15 * time.Minute
	base := 30 * time.Second
	shift := attempts - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 { // 2^10 * 30s already exceeds the cap
		shift = 10
	}
	d := base << shift
	if d > cap {
		return cap
	}
	return d
}

// CountPendingBackendOpsByBackend returns a map of backend name to the count
// of pending rows. Used to decorate Manage → Backends with a "pending on N
// nodes" chip without exposing the full queue.
func (r *NodeRegistry) CountPendingBackendOpsByBackend(ctx context.Context) (map[string]int, error) {
	type row struct {
		Backend string
		Count   int
	}
	var rows []row
	err := r.db.WithContext(ctx).Model(&PendingBackendOp{}).
		Select("backend, COUNT(*) as count").
		Group("backend").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("counting pending backend ops: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Backend] = r.Count
	}
	return out, nil
}

// DefaultNodeWeight is the weight of a node whose operator set none. Equal
// weights reproduce the plain least-in-flight order.
const DefaultNodeWeight = 100

// NormalizeNodeWeight maps an unset or invalid weight (< 1) to the default.
func NormalizeNodeWeight(w int) int {
	if w < 1 {
		return DefaultNodeWeight
	}
	return w
}

// weightedLoadOrder is the cold-placement order among loaded nodes: the node
// with the lowest (total in-flight + 1) / weight first. The scale keeps the
// integer division precise on SQLite and Postgres alike.
const weightedLoadOrder = "(COALESCE(load.total_inflight, 0) + 1) * 1000000 / COALESCE(NULLIF(backend_nodes.weight, 0), 100) ASC, backend_nodes.available_vram DESC"
