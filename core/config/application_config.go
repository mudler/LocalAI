package config

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/diagnostics"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/vrambudget"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

// AddonConfig is startup-only deployment configuration. Authority is injected
// by the embedding host and cannot be loaded from runtime settings.
type AddonConfig struct {
	RequireVerifiedManualFiles bool
	Transport                  *gateway.CarrierConfig `json:"-" yaml:"-"`
	ListenAddress              string

	// Frontend is set for the frontend role, also when add-ons are off. A
	// frontend keeps no owner state, so it never opens the library store.
	Frontend bool
	// Unwritable is set when add-ons are off because LocalAI cannot write the
	// add-on folder, not because the operator turned them off.
	Unwritable bool
	// DedicatedOwner has no implicit legacy policy source. Migration must name
	// an explicitly selected owner configuration; frontend state is never imported.
	DedicatedOwner bool
	// FirstInstall is set only by server startup for a data root with pending
	// first-install provenance (including a retry after interrupted startup).
	// An unmarked root, even without owner settings, is not a first install.
	FirstInstall bool `json:"-" yaml:"-"`
	// MigrateHostSettings selects only this owner process's effective legacy policy.
	MigrateHostSettings   bool
	HostSettingsMigration *hostsettings.Migration `json:"-" yaml:"-"`

	Enabled                                            bool
	InstanceID, OwnerID, OwnerAddress, StorageID, Root string
	SharedStorage                                      bool
	// OwnershipMode is "named-user" (the default when empty) or "local-owner".
	// Local-owner mode is never inferred from a request. The CLI sets it as the
	// documented default when authentication is off and the operator chose no
	// mode. Every caller that reaches the addon routes shares one authority and
	// sharing is disabled.
	// Every frontend of a deployment must use the same value.
	OwnershipMode string
	// OfficialLibrary registers the official add-on library on the first start,
	// when the owner has no sources.json yet. A sources.json that exists is
	// never changed by it, so a library the admin removed stays removed.
	OfficialLibrary bool
	// OfficialBackendLibrary also registers the backend library on the first
	// start, under the same rule: a sources.json that exists is never changed,
	// so a library the admin removed stays removed. It is on by default, but
	// whether it is enabled depends on the build (core/library.BackendSource):
	// a build that reads the backend gallery lists the library and leaves it
	// off.
	OfficialBackendLibrary bool
	// WSLDistro is the WSL 2 distribution that runs the add-ons whose
	// manifest has osSettings.windows.execution "wsl2" (Windows only). Empty is
	// the default distribution of WSL.
	WSLDistro string
	// BackendMaxBytes bounds the compressed size of one backend image
	// installed from a library; zero is 8 GiB. Add-ons keep their own limit.
	BackendMaxBytes int64
	Host            contract.HostCompatibility
	AdminCheck      func(context.Context, contract.Actor) error `json:"-" yaml:"-"`
	// BackupKeep is how many backups of one add-on the owner keeps; zero is
	// three. BackupMaxAge removes older ones; zero keeps them by count only.
	// The newest verified backup and the recovery copy of an upgrade are
	// never removed by either.
	BackupKeep   int
	BackupMaxAge time.Duration
	// UpdateCacheTTL is how long an answer of the update check, and the
	// library data under it, counts as fresh; zero is 15 minutes.
	// UpdateRefreshInterval is the least time between two explicit refreshes
	// of one add-on and of one library; zero is 15 seconds.
	UpdateCacheTTL        time.Duration
	UpdateRefreshInterval time.Duration
	// ArtifactExpiry is how long a private file result stays downloadable;
	// zero is the contract default of one hour. It is a programmatic option
	// that no flag sets: the acceptance fixture shortens it to test expiry.
	ArtifactExpiry time.Duration
}

// IsFrontend says whether this process is an add-on frontend: the role was set,
// or the instance is not the owner it forwards to.
func (c AddonConfig) IsFrontend() bool {
	return c.Frontend || (c.Enabled && c.OwnerID != "" && c.InstanceID != c.OwnerID)
}

func WithAddons(c AddonConfig) AppOption {
	return func(o *ApplicationConfig) { o.Addons = c }
}

type ApplicationConfig struct {
	chatSelection *chatSelectionState
	// apiKeys keeps the API keys of each source apart, so that a change of
	// one source never brings back or drops the keys of another.
	apiKeys *apiKeySourcesState
	// OfficialLibraries is the switch for the shipped default library sources
	// of every kind. On by default; off keeps them listed but unread.
	OfficialLibraries bool

	Addons AddonConfig `json:"-" yaml:"-"`

	// Plugins holds the settings of the plugins in the Claude Code plugin
	// format.
	Plugins PluginsConfig `json:"-" yaml:"-"`

	// AddonHostOps maps an add-on ID to the host operation prefixes it may
	// call. It is startup-only. Nil or empty means no add-on gets a host
	// operation endpoint.
	AddonHostOps map[string][]string `json:"-" yaml:"-"`
	// AddonHostOpsSource names where the startup grants came from: flag,
	// environment, policy or empty. It never holds a path.
	AddonHostOpsSource string `json:"-" yaml:"-"`
	// AddonHostDeny maps an add-on ID, or "*" for all, to host operation
	// prefixes, exact names or "*" that no grant may enable. Startup-only;
	// deny set in the UI is stored separately and applies live.
	AddonHostDeny map[string][]string `json:"-" yaml:"-"`
	// AddonHostBlanket is the blanket approval mode set by the deployment
	// ("off", "official", "any"). Empty leaves the choice to the UI.
	AddonHostBlanket string `json:"-" yaml:"-"`
	// AddonHostUIGrantsLocked makes the UI grant store read-only, so the
	// policy file and flags are the only source of grants.
	AddonHostUIGrantsLocked bool `json:"-" yaml:"-"`
	// AddonHostUIGrantsWithoutAuth turns UI host grants on although
	// authentication is off. Without it they are locked in that mode, since
	// anyone who can reach the port could change them.
	AddonHostUIGrantsWithoutAuth bool `json:"-" yaml:"-"`
	// AddonPreinstall lists the add-ons to install at start from signed
	// bundle files. Read once from the deployment file.
	AddonPreinstall AddonPreinstall `json:"-" yaml:"-"`

	// DiagnosticsRecorder is startup-only and local to this frontend process.
	DiagnosticsRecorder *diagnostics.Recorder `json:"-" yaml:"-"`

	// ProxyAPIKeyEnvLookup resolves upstream credentials at the CLI boundary.
	ProxyAPIKeyEnvLookup func(string) string `json:"-" yaml:"-"`

	Context          context.Context
	ConfigFile       string
	SystemState      *system.SystemState
	ExternalBackends []string

	// ModelArtifactMaterializer is a controller-only acquisition capability.
	// It is excluded from serialization so credentials captured by its concrete
	// implementation cannot enter persisted settings or distributed payloads.
	ModelArtifactMaterializer ArtifactMaterializer `json:"-" yaml:"-"`
	ModelPreloadRenderMode    string               `json:"-" yaml:"-"`
	DisableModelPreloadColor  bool                 `json:"-" yaml:"-"`

	// WebRTCNAT1To1IPs, when set, are advertised as the host ICE candidates for
	// /v1/realtime WebRTC instead of every local interface address. Needed when
	// the routable address differs from what pion gathers — e.g. Docker host
	// networking (where pion also offers unreachable bridge IPs) or NAT.
	WebRTCNAT1To1IPs []string
	// WebRTCICEInterfaces, when set, restricts ICE candidate gathering to these
	// network interfaces (e.g. eth0), filtering out docker0/veth noise.
	WebRTCICEInterfaces []string
	// WebRTCUDPPort, when positive, is the shared UDP port used by all WebRTC
	// peer connections. Zero keeps pion's default ephemeral-port behavior.
	WebRTCUDPPort                       int
	UploadLimitMB, Threads, ContextSize int
	ArtifactDownloadConcurrency         int

	// ThreadsAutoDetected is true when Threads is the default detected on
	// this host at startup: no flag, environment variable or saved setting
	// set it. In distributed mode a worker then uses its own default.
	ThreadsAutoDetected bool

	// MaxConcurrentBackendOperations bounds how many backend install, upgrade
	// and delete operations run at once. Always >= 1.
	MaxConcurrentBackendOperations int
	// liveMaxBackendOps mirrors MaxConcurrentBackendOperations for readers on
	// other goroutines, since a runtime settings change can land at any time.
	liveMaxBackendOps atomic.Int64

	// MaxConcurrentModelOperations bounds how many model install, upgrade and
	// delete operations run at once. Always >= 1. Operations on the same
	// model never overlap.
	MaxConcurrentModelOperations int
	liveMaxModelOps              atomic.Int64

	F16                          bool
	Debug                        bool
	LogClient                    bool
	TrustedProxies               string // comma-separated IPs/CIDRs whose forwarding headers are believed
	EnableTracing                bool
	MaxConcurrentBackendRequests int
	TracingMaxItems              int
	TracingMaxBodyBytes          int // Per-body cap for captured request/response bodies; 0 disables the cap
	EnableBackendLogging         bool
	BackendLogs                  BackendLogsConfig
	GeneratedContentDir          string

	UploadDir string
	DataPath  string // Persistent data directory for collectiondb, agents, etc.

	// VoiceProfilesPerUser and VoiceProfileBytesPerUser limit the voice
	// profiles, and the bytes of their reference audio, that one user who is
	// not an administrator may own. Zero means no limit; a negative value
	// keeps the default of the voice profile store (20 profiles, 100 MiB).
	VoiceProfilesPerUser     int
	VoiceProfileBytesPerUser int64

	DynamicConfigsDir             string
	DynamicConfigsDirPollInterval time.Duration
	CORS                          bool
	DisableCSRF                   bool
	// DisableHTTPCompression turns off the gzip response middleware. Gzip is
	// on by default because the React UI bundle and the admin JSON APIs are
	// text-heavy; turn it off only when a fronting proxy already compresses.
	DisableHTTPCompression bool
	// HTTPCompressionMinLength is the response-size floor (bytes) below which
	// gzip is skipped. 0 keeps middleware.DefaultCompressionMinLength.
	HTTPCompressionMinLength int
	PreloadJSONModels        string
	PreloadModelsFromPath    string
	CORSAllowOrigins         string
	ApiKeys                  []string
	// P2P configures the P2P layer (p2pnet): mode, discovery, relays.
	P2P P2PSettings
	// P2PRelayOverrides replaces the configured relay list at startup. Nil leaves it
	// unchanged; ["none"] selects direct connections only.
	P2PRelayOverrides []string

	// ExternalBaseURL is the externally visible base URL of this instance
	// (scheme+host[:port]), set via LOCALAI_BASE_URL. When non-empty it is
	// authoritative for every self-referential URL LocalAI emits (OAuth
	// callbacks, generated image/video links, async job StatusURLs),
	// overriding proxy-header detection. Empty = derive from request headers.
	ExternalBaseURL string

	// DisableStats turns off per-request token tracking. By default the
	// routing module's billing recorder runs in every mode (including
	// no-auth single-user) so dashboards and `/api/usage` are immediately
	// useful; set this to opt out of that, e.g., for ephemeral CI runs
	// or privacy-strict deployments where no token-count history should
	// touch disk or memory.
	DisableStats bool

	// RouterDecisionLog retains the bounded in-memory routing log even when
	// billing stats are disabled. It does not enable token usage recording.
	RouterDecisionLog bool

	// MITMListen is the address (host:port) the cloudproxy MITM
	// listener binds on. Empty disables the MITM proxy entirely.
	// Use case: redacting PII from Claude Code / Codex CLI traffic
	// without LocalAI holding the upstream API key. Clients set
	// HTTPS_PROXY=http://localai:port and trust the CA cert
	// LocalAI exposes at /api/middleware/proxy-ca.crt.
	MITMListen string

	// TLSFingerprint is the SHA-256 of the certificate the API server presents,
	// in lower case hex, or empty when it serves plain HTTP. The pairing of a
	// client offers it so that the client can pin the certificate.
	TLSFingerprint string

	// PIIDefaultDetectors lists token-classification (NER) detector model
	// names applied to any PII-enabled model that does not name its own
	// pii.detectors. This makes cloud-proxy / MITM redaction work out of the
	// box (those default to PII-enabled but carry no detector list) and lets
	// an operator set one detector for the whole instance. Set at runtime via
	// POST /api/settings; read live by Application.ResolvePIIPolicy.
	PIIDefaultDetectors []string

	// MITMCADir holds the persisted MITM proxy CA cert and private
	// key. The CA is generated on first start; subsequent starts
	// reload it so clients keep trusting the same root. The key
	// file is mode 0600.
	MITMCADir string

	DisableWebUI                       bool
	OllamaAPIRootEndpoint              bool
	EnforcePredownloadScans            bool
	OpaqueErrors                       bool
	UseSubtleKeyComparison             bool
	DisableApiKeyRequirementForHttpGet bool
	DisableMetrics                     bool
	HttpGetExemptedEndpoints           []*regexp.Regexp
	DisableGalleryEndpoint             bool
	DisableMCP                         bool
	LoadToMemory                       []string

	Galleries        []Gallery
	BackendGalleries []Gallery

	ExternalGRPCBackends map[string]string

	AutoloadGalleries, AutoloadBackendGalleries bool
	VRAMPersistentCache                         bool
	AutoUpgradeBackends                         bool
	AutoUpgradeAddons                           bool
	// KeepPreviousVersions keeps the one version an update replaced, of each
	// backend and each model, so an administrator can roll back to it.
	KeepPreviousVersions      bool
	PreferDevelopmentBackends bool

	// Reclaim is the storage reclaim settings. Guarded by reclaimMu: use
	// ReclaimSnapshot and SetReclaim.
	Reclaim   ReclaimConfig
	reclaimMu sync.RWMutex

	// PromptCache is the disk tier of the llama.cpp prompt cache.
	PromptCache PromptCacheConfig
	// PromptCachePath is the root of the disk tier of this node when the
	// operator sets it; it wins over <DataPath>/prompt-cache.
	PromptCachePath string
	// PromptCacheAutoQuota returns the automatic per-user quota of the disk
	// tier in bytes (0 = none), so a backend enforces it on each write and
	// not only at the next janitor sweep. Set when the tier starts.
	PromptCacheAutoQuota func() int64

	// UpgradeRunKeep is the most finished upgrade runs kept. Zero means 200
	// (upgraderun.DefaultRetention), a negative value keeps any number.
	UpgradeRunKeep int
	// UpgradeRunRetentionDays is how long finished upgrade runs are kept.
	// Zero means 30 days, a negative value keeps them forever.
	UpgradeRunRetentionDays int

	// RequireBackendIntegrity promotes a missing SHA256 (tarball/HTTP URIs)
	// or missing verification policy (OCI URIs) from a warning to a hard
	// failure during backend install/upgrade. Off by default to keep
	// upgrades non-breaking; operators opt in explicitly via
	// --require-backend-integrity / LOCALAI_REQUIRE_BACKEND_INTEGRITY.
	RequireBackendIntegrity bool

	// DisableBackendInstall mirrors SystemState.DisableBackendInstall for the
	// HTTP layer: admission guards and the capability surfaces read it here.
	DisableBackendInstall bool

	SingleBackend     bool // Deprecated: use MaxActiveBackends = 1 instead
	MaxActiveBackends int  // Maximum number of active backends (0 = unlimited, 1 = single backend mode)
	WatchDogIdle      bool
	WatchDogBusy      bool
	WatchDog          bool

	// Memory Reclaimer settings (works with GPU if available, otherwise RAM)
	MemoryReclaimerEnabled   bool    // Enable memory threshold monitoring
	MemoryReclaimerThreshold float64 // Threshold 0.0-1.0 (e.g., 0.95 = 95%)

	// VRAMBudget optionally caps how much VRAM this instance uses for model
	// allocation, as "80%" or "12GB". Empty = use full detected VRAM.
	VRAMBudget string

	// Eviction settings
	ForceEvictionWhenBusy    bool          // Force eviction even when models have active API calls (default: false for safety)
	SizeAwareEviction        bool          // Evict largest models first rather than least-recently-used (default: false)
	VRAMRequirementEviction  bool          // Evict oldest idle models until eligible GPUs meet a model's vram_requirement (default: false)
	LRUEvictionMaxRetries    int           // Maximum number of retries when waiting for busy models to become idle (default: 30)
	LRUEvictionRetryInterval time.Duration // Interval between retries when waiting for busy models (default: 1s)
	// DisableModelSwap stops a load from unloading another model to make
	// room. The load waits for the LRU retry window, then fails with a
	// retryable 503. Stored negated so the zero value keeps swap on.
	DisableModelSwap bool
	// DistributedMemoryEviction lets the distributed scheduler unload idle
	// models on a node to make room for a model whose size estimate is read
	// from its local weight file. Such an estimate can be too high, so it
	// never refuses a load; without this setting it does not evict either.
	DistributedMemoryEviction bool

	// ModelLoadFailureCooldown is the base cooldown applied after a model load
	// fails: new load attempts for that model are refused (HTTP 503 + Retry-After)
	// until it elapses, doubling per consecutive failure up to a 5m cap and reset
	// on success. Prevents a client polling a broken model from respawning a
	// crashing backend on every request. 0 disables it. Default: 10s.
	ModelLoadFailureCooldown time.Duration

	ModelsURL []string

	WatchDogBusyTimeout, WatchDogIdleTimeout time.Duration
	WatchDogInterval                         time.Duration // Interval between watchdog checks

	MachineTag string

	APIAddress string

	LlamaCPPTunnelCallback func(tunnels []string)
	MLXTunnelCallback      func(tunnels []string)

	DisableRuntimeSettings bool

	OpenResponsesStoreTTL time.Duration // TTL for Open Responses store (0 = no expiration)

	PathWithoutAuth []string

	// Collections (the knowledge base)
	Collections CollectionsConfig

	// ChatsVisionModel and ChatsTranscriptionModel are the models the chats'
	// media tools use to describe images and transcribe audio. Empty: the first
	// installed model with that capability.
	ChatsVisionModel        string
	ChatsTranscriptionModel string

	// Authentication & Authorization
	Auth AuthConfig

	// Distributed / Horizontal Scaling
	Distributed DistributedConfig

	// AcceptWorkers turns on the worker pool of a single-machine instance
	// (--accept-workers): workers join with a join token and take model
	// loads, with a SQLite registry and no PostgreSQL or NATS. The
	// application stays single-machine for everything else. Off by default;
	// read it with WorkerPoolEnabled.
	AcceptWorkers bool

	// AcceptWorkersAuto is --accept-workers=auto, the default of the command
	// line: the pool is not built at start, and is built at the first call
	// that needs it (a join token, a worker that connects, the workers list).
	// AcceptWorkers wins when both are set.
	AcceptWorkersAuto bool

	// LocalInference is the local_inference setting: disabled or auto. Empty
	// means not chosen; read it with EffectiveLocalInference.
	LocalInference string

	// ExposeNodeHeader, when true, activates middleware.ExposeNodeHeader on
	// the inference routes (OpenAI chat/completions/embeddings, Anthropic
	// /v1/messages, Ollama /api/chat,/api/generate,/api/embed). The
	// middleware wraps the response writer and attaches an "X-LocalAI-Node"
	// response header carrying the ID of the distributed-mode worker node
	// that served the request. Off by default because the node ID is
	// internal topology that can aid attacker reconnaissance if surfaced on
	// a public endpoint; operators opt in explicitly via
	// --expose-node-header / LOCALAI_EXPOSE_NODE_HEADER for debugging,
	// observability and load-balancer attribution.
	ExposeNodeHeader bool

	// DisableSharedPages turns off the pages of shared folders: they are not
	// listed as runnable, do not open and their bridge refuses every call.
	// Runtime-toggleable via /api/settings (shared_pages_enabled).
	DisableSharedPages bool

	// DisableUserPageShares turns off the pages that people share from their
	// own homes: nobody can share one, the ones already shared do not open
	// and are listed as turned off, and their owners can still take them
	// back. Runtime-toggleable via /api/settings (user_page_shares_enabled).
	DisableUserPageShares bool

	// DisablePageArea turns off the page area of Home for every user: a
	// pageArea of home.json is ignored and the area says an administrator
	// turned it off. Runtime-toggleable via /api/settings
	// (home_page_area_enabled).
	DisablePageArea bool

	// ChatsHostExec is who gets the chats' built-in bash, which runs commands
	// on this machine with no isolation: off, ask (administrators, with a card
	// for each command) or on. Empty: off with accounts, ask without.
	// Runtime-toggleable via /api/settings (chats_host_exec).
	ChatsHostExec string
	// MCPStdio says who may save and start stdio MCP servers, which run a
	// command on this machine: off, admin or on. Empty: admin with accounts,
	// on without. Runtime-toggleable via /api/settings (mcp_stdio).
	MCPStdio string
	// ChatsAutoResume makes the server go on by itself with a chat turn that
	// a restart interrupted (LOCALAI_CHATS_AUTO_RESUME). Read at startup.
	ChatsAutoResume bool
	// ChatsModelLoadWait is how long a chat turn waits, in total, for a model
	// that is still loading (LOCALAI_CHATS_MODEL_LOAD_WAIT). Zero is the
	// default of the chats. Read at startup.
	ChatsModelLoadWait time.Duration
	// ChatsToolProviders pins, for a built-in chat tool or skill that several
	// add-ons replace, the add-on that serves it (tool or skill name -> add-on
	// ID). Tool and skill names never overlap.
	ChatsToolProviders map[string]string

	// DisableChats turns off the whole chats surface: the /api/chats API, saved
	// agents, triggers, connectors and the agent tasks and jobs. Nothing starts
	// (no loop, bot or trigger runner).
	DisableChats bool
	// DisableTriggers and DisableConnectors turn off one part of the chats:
	// the trigger runner, or the connector bots. The API for the part answers
	// 404.
	DisableTriggers   bool
	DisableConnectors bool
	// DisableConnectorTalkback hides the tool with which an agent writes to a
	// chat of its connection and stops the reports of triggers to a channel.
	// Owner notices keep working.
	DisableConnectorTalkback bool
	// SkipBindingCapsMigration keeps the one-time grant of the usual
	// permissions to old connector bindings from running.
	SkipBindingCapsMigration bool
	// AutomationsSkipApprovals turns off the approvals of the automations
	// (they are opt-in per step): a step whose approval is on runs at once, and the skip is written to the events of its run. Off by
	// default. Runtime-toggleable via /api/settings
	// (automations_skip_approvals) and read before each step, so a change
	// applies to the next step.
	AutomationsSkipApprovals bool
	// AutomationsPollInterval is the operator's shortest time between two
	// polls of one source of a watched add-on event; the host never polls more
	// often than once a minute.
	AutomationsPollInterval time.Duration
	// AgentJobRetentionDays is how long finished agent jobs are kept. Zero
	// means DefaultAgentJobRetentionDays.
	AgentJobRetentionDays int
	// MCPCIJobTimeout is the longest an agent job may run. Zero means
	// DefaultMCPCIJobTimeout.
	MCPCIJobTimeout time.Duration
	// TriggerRunKeep is the number of finished runs kept for each trigger
	// (beyond the last two days). Zero means triggers.DefaultKeepRuns, a negative
	// value keeps every run.
	TriggerRunKeep int
	// TriggerRunRetentionDays is how long finished trigger runs are kept. Zero
	// means 30 days (triggers.DefaultRunMaxAge), a negative value keeps them forever.
	TriggerRunRetentionDays int

	// MCPConnectorsAllowPrivate lets the MCP connectors that users define reach
	// addresses on private networks (loopback, link-local, RFC 1918, metadata).
	// Off by default: such an address lets a user probe the internal network
	// through the server. Runtime-toggleable via /api/settings.
	MCPConnectorsAllowPrivate bool

	// The built-in web tools of the chats. Each is runtime-toggleable via
	// /api/settings and read at each turn. DisableChatsWebSearch and
	// DisableChatsWebFetch are stored as the negation (chats_web_search,
	// chats_web_fetch), so both tools are on by default. ChatsWebSearXNGURL
	// is the address of a SearXNG instance, used alone unless
	// ChatsWebSearchProviders lists other providers.
	// ChatsWebAllowPrivate lets web_fetch reach addresses on private networks
	// (never the cloud metadata addresses). ChatsWebPorts is a comma list of
	// the ports web_fetch may use; empty means 80 and 443.
	DisableChatsWebSearch bool
	DisableChatsWebFetch  bool
	ChatsWebSearXNGURL    string
	// ChatsWebSearchProviders is the order of the search providers of
	// web_search, comma separated (see ParseSearchProviders). Empty means
	// the default order.
	ChatsWebSearchProviders string
	ChatsWebAllowPrivate    bool
	ChatsWebPorts           string

	// ClientJobsAllowAllTools lifts the read-only rule of the jobs that an add-on
	// starts for a paired client: they may then use the write and act tools that
	// the agent of the task is set up with, as an ordinary job of the task may,
	// and no grant the agent does not hold. Off by default: such a job reads
	// and reports only. It is read when a job runs.
	ClientJobsAllowAllTools bool

	// ChatTraceCapture keeps what each chat turn sent to the model, tool
	// schemas and messages, with the chat. Off by default. It is read at each
	// model request. An incognito chat is never recorded.
	ChatTraceCapture bool

	// The network of the commands that chats run in the Sandbox, through the
	// host proxy. Each is runtime-toggleable via /api/settings and read at
	// each check, so no restart. ChatsEgressCeiling is the widest preset
	// (off, registries, all) any chat may use; ChatsEgressDefault the preset
	// of a new chat, capped by the ceiling. ChatsEgressAllowPrivate lets an
	// administrator's rule or card answer reach private addresses (never the
	// metadata addresses). ChatsEgressPorts is a comma list of the ports a
	// command may reach (empty: 80 and 443), ChatsEgressExtraRegistries a
	// comma list of host names added to the package registries, and
	// ChatsEgressAllowedHosts exact hosts (host or host:port, comma separated)
	// that any chat with the network on may always reach;
	// ChatsEgressAuditDays how long the audit keeps a line (0: 30 days).
	ChatsEgressCeiling         string
	ChatsEgressDefault         string
	ChatsEgressAllowPrivate    bool
	ChatsEgressPorts           string
	ChatsEgressExtraRegistries string
	ChatsEgressAllowedHosts    string
	ChatsEgressAuditDays       int

	// WorkerHistoryRetentionDays is how long the 5-minute rows of the worker
	// history are kept (0: DefaultWorkerHistoryDays), and
	// WorkerHistoryDailyRetentionDays how long the daily rows are
	// (0: DefaultWorkerHistoryDailyDays). Runtime-settable via /api/settings
	// and read at each cleanup. Guarded by chatsLimitsMu.
	WorkerHistoryRetentionDays      int
	WorkerHistoryDailyRetentionDays int

	// chatsLimitsMu guards ChatsEgressAuditDays and the chats_loop_* limits.
	// Background goroutines (the audit prune, the loop runner) read them
	// while a settings POST rewrites them; use the Effective getters and the
	// registry setters, which hold it.
	chatsLimitsMu sync.RWMutex

	// ChatsMaxIterations is the step limit of the tool loop of one chat turn:
	// how many rounds of tool calls the model may make before it must answer.
	// A turn that reaches it ends as paused, and the person can let it go on.
	// 0: DefaultChatsMaxIterations. A model's agent.max_iterations wins.
	// Runtime-settable via /api/settings (chats_max_iterations).
	ChatsMaxIterations int
	// ChatsAddonToolLimit is the most add-on tools one chat is offered, 0:
	// DefaultChatsAddonToolLimit. Runtime-settable via /api/settings
	// (chats_addon_tool_limit). Guarded by chatsLimitsMu.
	ChatsAddonToolLimit int

	// ChatsGoalMaxTurns is the most turns the server starts by itself for one
	// goal of a chat, and ChatsGoalMaxSteps the most model requests the turns
	// of one goal make, before the goal pauses. 0: the defaults. Runtime-settable
	// via /api/settings (chats_goal_max_turns, chats_goal_max_steps).
	ChatsGoalMaxTurns int
	ChatsGoalMaxSteps int
	// The limits of the loops of the chats (a prompt a chat repeats by
	// itself). Zero means the default. Runtime-settable via /api/settings
	// (chats_loop_min_interval, chats_loop_max_runs, chats_loop_max_per_chat,
	// chats_loop_max_per_user, chats_loop_daily_runs,
	// chats_loop_daily_script_checks); read at each use.
	ChatsLoopMinInterval time.Duration
	ChatsLoopMaxRuns     int
	ChatsLoopMaxPerChat  int
	ChatsLoopMaxPerUser  int
	ChatsLoopDailyRuns   int
	// ChatsLoopDailyScriptChecks is the number of checks of waits on a
	// command one owner may spend in a UTC day. It is a budget apart from
	// ChatsLoopDailyRuns: a check starts a process and calls no model.
	ChatsLoopDailyScriptChecks int

	// The limits of the triggers of the chats. Zero means the default.
	// Runtime-settable via /api/settings (chats_trigger_run_limit,
	// chats_trigger_max_per_user, chats_trigger_max_daily_cap); read at each use.
	ChatsTriggerRunLimit    time.Duration
	ChatsTriggerMaxPerUser  int
	ChatsTriggerMaxDailyCap int

	// The limits of the agent runs that one delegation to an add-on may
	// start (agent.run). Zero means the default. Runtime-settable via
	// /api/settings (chats_addon_runs_per_hour, chats_addon_runs_at_once);
	// read at each start.
	ChatsAddonRunsPerHour int
	ChatsAddonRunsAtOnce  int

	// The most runs of saved agents that may go at the same time on this
	// server, from chats, triggers and add-ons, for all people. Zero means
	// the default. Runtime-settable via /api/settings (chats_agent_runs_at_once);
	// read at each start. An agent's own "runs at once" is capped by it.
	ChatsAgentRunsAtOnce int

	// The limits of the direct tool calls of one delegation to an add-on
	// (tool.call). Zero means the default. Runtime-settable via /api/settings
	// (chats_addon_tool_calls_per_hour, chats_addon_tool_calls_at_once);
	// read at each call.
	ChatsAddonToolCallsPerHour int
	ChatsAddonToolCallsAtOnce  int

	// The limits of the files kept from one result of a connector tool: how
	// many, and the MiB of all of them together. Zero means the default.
	// Runtime-settable via /api/settings (chats_mcp_result_max_files,
	// chats_mcp_result_max_mb); read at each call.
	ChatsMCPResultMaxFiles int
	ChatsMCPResultMaxMB    int
	// ChatsMCPResultTotalMB bounds the files of connector tools that one chat
	// holds together. Zero takes the default (see
	// EffectiveChatsMCPResultTotalMB). Runtime-settable via /api/settings
	// (chats_mcp_result_total_mb); read at each call.
	ChatsMCPResultTotalMB int

	// DisableChatsSavedAgents switches off, for every chat, the saved agents
	// as sub-agents (list_agents and the agent argument of spawn_agent).
	// Stored as the negation (chats_saved_agents), so it is on by default;
	// each chat still has to switch it on. Read at each turn.
	DisableChatsSavedAgents bool

	// DisableChatsLocalAIClient and DisableChatsLocalAIAdmin switch off, for
	// every chat, the two built-in groups of LocalAI tools: the client tools
	// (inference) and the admin tools (the LocalAI Assistant's management
	// tools). Stored as the negation (chats_localai_client,
	// chats_localai_admin), so both are on by default. Read at each turn.
	DisableChatsLocalAIClient bool
	DisableChatsLocalAIAdmin  bool

	// AdminOffByDeprecatedOption is true when the admin group was switched
	// off by the deprecated --disable-local-ai-assistant option or its
	// variable. This is an operator choice: a stored chats_localai_admin=true,
	// at startup or in a later runtime settings change, does not override it.
	AdminOffByDeprecatedOption bool

	// ExplicitSettings are the runtime settings (by JSON name) that the
	// environment or a flag set, even to the default value. In distributed
	// mode a security setting set there is a floor the cluster settings
	// cannot lower on this frontend (see EnvClusterSettings); a value equal
	// to the default cannot be told apart from an unset one otherwise.
	ExplicitSettings []string

	// Incognito is the setting incognito: allow (empty) or forbid. It decides
	// whether web UI sessions may start incognito conversations. Read at each
	// request, see IncognitoPolicy.
	Incognito string
	// IncognitoMaxLevelName is the setting incognito_max_level: memory-off or
	// zero-retention (empty). An administrator who needs audit logs allows
	// memory isolation only. See IncognitoMaxLevel.
	IncognitoMaxLevelName string

	// ChatsToolSearch is the setting chats_tool_search: whether the large
	// LocalAI tool groups and the deferred add-on tools are replaced by the
	// three tool-search tools. One of
	// the ToolSearch* values; empty means auto. Read at each turn.
	ChatsToolSearch        string
	ChatsToolBudgetPercent *int // nil uses the default, zero disables the tool budget

	// DisableChatsWorkFolder stops the steering of the chats' working files:
	// the prompt no longer names the chat's work folder (Chats/<chat>/work)
	// for scripts, logs and drafts, and a helper file saved elsewhere gets no
	// nudge. Stored as the negation (chats_work_folder), so it is on by
	// default. Read at each turn.
	DisableChatsWorkFolder bool

	// DisableChatsIndexFiles stops the reading of the text of PDF, Word,
	// Excel and PowerPoint files in the chats' files, which search_files and
	// the Files page search. Stored as the negation (chats_index_files), so
	// it is on by default. ChatsIndexMaxTextBytes is the most text kept for
	// one file (chats_index_max_text_bytes; 0: 2 MiB). Both are read at each
	// pass of the indexer, so no restart.
	DisableChatsIndexFiles bool
	ChatsIndexMaxTextBytes int

	// BlobCacheSizeMiB limits the local cache of the contents of files on a
	// network disk (blob_cache_size_mib): 0 is automatic, -1 off; read at each use.
	// BlobCachePath is its folder, "" for the default on the local disk.
	BlobCacheSizeMiB int
	BlobCachePath    string

	// ChatsExtractMaxBytes and ChatsExtractMaxEntries are the limits of
	// "Extract here" on the Files page (chats_extract_max_bytes and
	// chats_extract_max_entries; 0: the defaults). ChatsExtractSevenZipRar
	// turns on 7z and RAR archives (chats_extract_7z_rar; off by default).
	// All three are read at each request.
	ChatsExtractMaxBytes    int64
	ChatsExtractMaxEntries  int
	ChatsExtractSevenZipRar bool

	// DisableChatSuggestions stops the assistant from offering things (to
	// remember a name, to make a shortcut, to update a widget on a schedule)
	// to users who did not choose for themselves. Runtime-toggleable via
	// /api/settings as chats_suggestions (stored as the negation).
	DisableChatSuggestions bool

	// LegacyNavigation shows the previous sidebar. See WithLegacyNavigation.
	LegacyNavigation bool

	// Branding / whitelabeling — runtime-mutable via /api/settings (text) and
	// /api/branding/asset/:kind (binary uploads). All values optional; empty
	// strings fall back to bundled LocalAI defaults.
	Branding BrandingConfig

	// BrandingLayer is what an add-on set under Branding; nil where add-ons
	// cannot brand. Set once, before the HTTP server starts. See
	// EffectiveBranding.
	BrandingLayer BrandingLayerSource `json:"-" yaml:"-"`
}

const DefaultMaxConcurrentBackendRequests = 1024

// BrandingConfig holds the whitelabel/branding configuration of the instance.
// Text fields are exposed via the public GET /api/branding endpoint so the
// login page can read them before authentication. Binary asset filenames
// (logo, horizontal logo, favicon) are stored as basenames; the actual files
// live under {DynamicConfigsDir}/branding/. These are the administrator's
// values; an add-on layer under them is merged by EffectiveBranding.
type BrandingConfig struct {
	InstanceName       string
	InstanceTagline    string
	LogoFile           string
	LogoHorizontalFile string
	FaviconFile        string
	DefaultLanguage    string
}

// AuthConfig holds configuration for user authentication and authorization.
type AuthConfig struct {
	Enabled             bool
	DatabaseURL         string // "postgres://..." or file path for SQLite
	DatabaseMaxConns    int    // PostgreSQL pool limit; below one: the default
	GitHubClientID      string
	GitHubClientSecret  string
	GitHubAllowedOrgs   []string // GitHub sign-in needs an active membership of one of these orgs; empty: no limit
	OIDCIssuer          string   // OIDC issuer URL for auto-discovery (e.g. https://accounts.google.com)
	OIDCClientID        string
	OIDCClientSecret    string
	AdminEmail          string // auto-promote a verified OAuth/OIDC email on login
	LegacyOwnerEmail    string // account that keeps the root storage area created while auth was off
	RegistrationMode    string // "open" (CLI default), "approval" (fallback when empty), "invite"
	DisableLocalAuth    bool   // disable local email/password registration and login
	LinkVerifiedEmail   bool   // a first OAuth/OIDC sign-in with a verified email may sign in to the local account of that email (off: refused)
	APIKeyHMACSecret    string // HMAC secret for API key hashing; auto-generated if empty
	DefaultAPIKeyExpiry string // default expiry duration for API keys (e.g. "90d"); empty = no expiry
	SMTP                SMTPConfig
}

type SMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	TLS      string
}

func (c SMTPConfig) Enabled() bool {
	return strings.TrimSpace(c.Host) != "" && strings.TrimSpace(c.From) != ""
}

// CollectionsConfig holds the configuration of the collections service.
type CollectionsConfig struct {
	Enabled          bool   // default: true (disabled by LOCALAI_DISABLE_COLLECTIONS=true)
	StateDir         string // default: DynamicConfigsDir (LocalAI configuration folder)
	APIURL           string // default: self-referencing LocalAI (http://127.0.0.1:<port>)
	APIKey           string // default: first API key from LocalAI config
	DefaultModel     string
	CollectionDBPath string
	VectorEngine     string // default: "chromem"
	EmbeddingModel   string // default: "granite-embedding-107m-multilingual"
	RerankerModel    string // default: "" (searches are not reranked)
	MaxChunkingSize  int    // default: 400
	ChunkOverlap     int    // default: 0
	DatabaseURL      string
}

type AppOption func(*ApplicationConfig)

func WithProxyAPIKeyEnvLookup(lookup func(string) string) AppOption {
	return func(o *ApplicationConfig) { o.ProxyAPIKeyEnvLookup = lookup }
}

func NewApplicationConfig(o ...AppOption) *ApplicationConfig {
	opt := &ApplicationConfig{
		Context:                   context.Background(),
		Debug:                     true,
		ModelArtifactMaterializer: modelartifacts.NewDefaultManager(),
		OfficialLibraries:         true,
		KeepPreviousVersions:      true,
		ModelPreloadRenderMode:    "dark",
		// Capture backend process stdout/stderr into the per-model
		// BackendLogStore by default so the UI "Backend Logs" page works out
		// of the box in single mode, matching worker/distributed mode (which
		// force-enables it). It's a small in-memory ring buffer; the Settings
		// toggle can still turn it off (a persisted false wins - see
		// loadRuntimeSettingsFromFile).
		EnableBackendLogging:        true,
		VRAMPersistentCache:         true,
		PromptCache:                 DefaultPromptCacheConfig(),
		ArtifactDownloadConcurrency: modelartifacts.DefaultDownloadConcurrency,
		// Negative: the voice profile store keeps its own defaults, so a
		// config built without the CLI flags does not lose the limits.
		VoiceProfilesPerUser:     -1,
		VoiceProfileBytesPerUser: -1,

		MaxConcurrentBackendOperations: 2,
		MaxConcurrentModelOperations:   DefaultMaxConcurrentModelOperations,

		LRUEvictionMaxRetries:    30,               // Default: 30 retries
		LRUEvictionRetryInterval: 1 * time.Second,  // Default: 1 second
		ModelLoadFailureCooldown: 10 * time.Second, // Default: 10s base cooldown after a failed load
		// WatchDogInterval is intentionally left at the zero value here.
		// The startup loader applies a persisted runtime_settings.json value
		// only when the interval is still 0 (its "not set by env var"
		// heuristic, matching the idle/busy timeouts); a non-zero baseline
		// default would defeat that and silently revert a UI-saved Check
		// Interval to the default on every restart (#10601). The effective
		// 500ms default is supplied at the watchdog layer (DefaultWatchdogInterval)
		// when the value is still 0.
		MaxConcurrentBackendRequests: DefaultMaxConcurrentBackendRequests,
		TracingMaxItems:              1024,
		TracingMaxBodyBytes:          64 * 1024, // 64 KiB - caps each request/response body in the trace buffer
		Collections: CollectionsConfig{
			Enabled:         true,
			VectorEngine:    "chromem",
			EmbeddingModel:  "granite-embedding-107m-multilingual",
			MaxChunkingSize: 400,
		},
		PathWithoutAuth: []string{},
	}
	for _, oo := range o {
		oo(opt)
	}
	opt.SetMaxConcurrentBackendOperations(opt.MaxConcurrentBackendOperations)
	opt.SetMaxConcurrentModelOperations(opt.MaxConcurrentModelOperations)
	opt.selectionState()
	return opt
}

func WithModelsURL(urls ...string) AppOption {
	return func(o *ApplicationConfig) {
		o.ModelsURL = urls
	}
}

func WithSystemState(state *system.SystemState) AppOption {
	return func(o *ApplicationConfig) {
		o.SystemState = state
	}
}

func WithExternalBackends(backends ...string) AppOption {
	return func(o *ApplicationConfig) {
		o.ExternalBackends = backends
	}
}

func WithWebRTCNAT1To1IPs(ips ...string) AppOption {
	return func(o *ApplicationConfig) {
		o.WebRTCNAT1To1IPs = ips
	}
}

func WithWebRTCICEInterfaces(interfaces ...string) AppOption {
	return func(o *ApplicationConfig) {
		o.WebRTCICEInterfaces = interfaces
	}
}

func WithWebRTCUDPPort(port int) AppOption {
	return func(o *ApplicationConfig) {
		o.WebRTCUDPPort = port
	}
}

func WithMachineTag(tag string) AppOption {
	return func(o *ApplicationConfig) {
		o.MachineTag = tag
	}
}

func WithCors(b bool) AppOption {
	return func(o *ApplicationConfig) {
		o.CORS = b
	}
}

// WithExplicitSettings records runtime settings (by JSON name) that the
// environment or a flag set explicitly.
func WithExplicitSettings(keys ...string) AppOption {
	return func(o *ApplicationConfig) {
		o.ExplicitSettings = append(o.ExplicitSettings, keys...)
	}
}

func WithDisableCSRF(b bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableCSRF = b
	}
}

func WithDisableHTTPCompression(b bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableHTTPCompression = b
	}
}

func WithHTTPCompressionMinLength(n int) AppOption {
	return func(o *ApplicationConfig) {
		o.HTTPCompressionMinLength = n
	}
}

var EnableWatchDog = func(o *ApplicationConfig) {
	o.WatchDog = true
}

var EnableTracing = func(o *ApplicationConfig) {
	o.EnableTracing = true
}

var EnableBackendLogging = func(o *ApplicationConfig) {
	o.EnableBackendLogging = true
}

var EnableWatchDogIdleCheck = func(o *ApplicationConfig) {
	o.WatchDog = true
	o.WatchDogIdle = true
}

var DisableGalleryEndpoint = func(o *ApplicationConfig) {
	o.DisableGalleryEndpoint = true
}

var DisableMCP = func(o *ApplicationConfig) {
	o.DisableMCP = true
}

var EnableWatchDogBusyCheck = func(o *ApplicationConfig) {
	o.WatchDog = true
	o.WatchDogBusy = true
}

var DisableWebUI = func(o *ApplicationConfig) {
	o.DisableWebUI = true
}

var EnableOllamaAPIRootEndpoint = func(o *ApplicationConfig) {
	o.OllamaAPIRootEndpoint = true
}

var DisableRuntimeSettings = func(o *ApplicationConfig) {
	o.DisableRuntimeSettings = true
}

func SetWatchDogBusyTimeout(t time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.WatchDogBusyTimeout = t
	}
}

func SetWatchDogIdleTimeout(t time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.WatchDogIdleTimeout = t
	}
}

func SetWatchDogInterval(t time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.WatchDogInterval = t
	}
}

// EnableMemoryReclaimer enables memory threshold monitoring.
// When enabled, the watchdog will evict backends if memory usage exceeds the threshold.
// Works with GPU VRAM if available, otherwise uses system RAM.
var EnableMemoryReclaimer = func(o *ApplicationConfig) {
	o.MemoryReclaimerEnabled = true
	o.WatchDog = true // Memory reclaimer requires watchdog infrastructure
}

// SetMemoryReclaimerThreshold sets the memory usage threshold (0.0-1.0).
// When memory usage exceeds this threshold, backends will be evicted using LRU strategy.
func SetMemoryReclaimerThreshold(threshold float64) AppOption {
	return func(o *ApplicationConfig) {
		if threshold > 0 && threshold <= 1.0 {
			o.MemoryReclaimerThreshold = threshold
			o.MemoryReclaimerEnabled = true
			o.WatchDog = true // Memory reclaimer requires watchdog infrastructure
		}
	}
}

// SetVRAMBudget sets the VRAM allocation cap ("80%" or "12GB", "" = no cap).
func SetVRAMBudget(v string) AppOption {
	return func(o *ApplicationConfig) {
		o.VRAMBudget = v
	}
}

// WithMemoryReclaimer configures the memory reclaimer with the given settings
func WithMemoryReclaimer(enabled bool, threshold float64) AppOption {
	return func(o *ApplicationConfig) {
		o.MemoryReclaimerEnabled = enabled
		if threshold > 0 && threshold <= 1.0 {
			o.MemoryReclaimerThreshold = threshold
		}
		if enabled {
			o.WatchDog = true // Memory reclaimer requires watchdog infrastructure
		}
	}
}

// EnableSingleBackend is deprecated: use SetMaxActiveBackends(1) instead.
// This is kept for backward compatibility.
var EnableSingleBackend = func(o *ApplicationConfig) {
	o.SingleBackend = true
	o.MaxActiveBackends = 1
}

// SetMaxActiveBackends sets the maximum number of active backends.
// 0 = unlimited, 1 = single backend mode (replaces EnableSingleBackend)
func SetMaxActiveBackends(n int) AppOption {
	return func(o *ApplicationConfig) {
		o.MaxActiveBackends = n
		// For backward compatibility, also set SingleBackend if n == 1
		if n == 1 {
			o.SingleBackend = true
		}
	}
}

// GetEffectiveMaxActiveBackends returns the effective max active backends limit.
// It considers both MaxActiveBackends and the deprecated SingleBackend setting.
// If MaxActiveBackends is set (> 0), it takes precedence.
// If SingleBackend is true and MaxActiveBackends is 0, returns 1.
// Otherwise returns 0 (unlimited).
func (o *ApplicationConfig) GetEffectiveMaxActiveBackends() int {
	if o.MaxActiveBackends > 0 {
		return o.MaxActiveBackends
	}
	if o.SingleBackend {
		return 1
	}
	return 0
}

// WatchdogShouldRun reports whether the live watchdog process should be
// running for the current config. It mirrors the gating in
// (*Application).startWatchdog so the /api/settings start/stop decision and
// the startup path agree on a single source of truth: the watchdog runs when
// idle/busy checks are enabled (WatchDog), when LRU eviction is active
// (effective max active backends > 0), when the memory reclaimer is on, or
// when the VRAM-requirement policy needs the watchdog at load time.
func (o *ApplicationConfig) WatchdogShouldRun() bool {
	return o.WatchDog || o.GetEffectiveMaxActiveBackends() > 0 || o.MemoryReclaimerEnabled || o.VRAMRequirementEviction
}

// WithForceEvictionWhenBusy sets whether to force eviction even when models have active API calls
func WithForceEvictionWhenBusy(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.ForceEvictionWhenBusy = enabled
	}
}

// WithSizeAwareEviction enables size-aware eviction ordering.
// When true, the watchdog evicts the largest loaded model first rather than the
// least-recently-used one, keeping small utility models resident and maximizing
// memory freed per eviction.
func WithSizeAwareEviction(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.SizeAwareEviction = enabled
	}
}

// WithVRAMRequirementEviction enables the VRAM-requirement eviction policy.
// Only models whose config declares vram_requirement participate; the switch
// is off by default so existing deployments are unchanged.
func WithVRAMRequirementEviction(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.VRAMRequirementEviction = enabled
	}
}

// WithDistributedMemoryEviction sets ApplicationConfig.DistributedMemoryEviction.
func WithDistributedMemoryEviction(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DistributedMemoryEviction = enabled
	}
}

// DisableModelSwap turns model swap off (see ApplicationConfig.DisableModelSwap).
var DisableModelSwap = func(o *ApplicationConfig) {
	o.DisableModelSwap = true
}

// ModelSwapEnabled reports whether a load may unload another model to make room.
func (o *ApplicationConfig) ModelSwapEnabled() bool { return !o.DisableModelSwap }

// WithLRUEvictionMaxRetries sets the maximum number of retries when waiting for busy models to become idle
func WithLRUEvictionMaxRetries(maxRetries int) AppOption {
	return func(o *ApplicationConfig) {
		if maxRetries > 0 {
			o.LRUEvictionMaxRetries = maxRetries
		}
	}
}

// WithLRUEvictionRetryInterval sets the interval between retries when waiting for busy models
func WithLRUEvictionRetryInterval(interval time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		if interval > 0 {
			o.LRUEvictionRetryInterval = interval
		}
	}
}

// WithModelLoadFailureCooldown sets the base cooldown applied after a failed
// model load. 0 disables the cooldown, so unlike most options it accepts any
// non-negative value.
func WithModelLoadFailureCooldown(cooldown time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		if cooldown >= 0 {
			o.ModelLoadFailureCooldown = cooldown
		}
	}
}

var EnableGalleriesAutoload = func(o *ApplicationConfig) {
	o.AutoloadGalleries = true
}

var EnableBackendGalleriesAutoload = func(o *ApplicationConfig) {
	o.AutoloadBackendGalleries = true
}

func WithOfficialLibraries(v bool) AppOption {
	return func(o *ApplicationConfig) { o.OfficialLibraries = v }
}

func WithAutoUpgradeBackends(v bool) AppOption {
	return func(o *ApplicationConfig) { o.AutoUpgradeBackends = v }
}

func WithAddonPreinstall(p AddonPreinstall) AppOption {
	return func(o *ApplicationConfig) { o.AddonPreinstall = p }
}

// WithAutomationsPollInterval sets AutomationsPollInterval
// (LOCALAI_AUTOMATIONS_POLL_INTERVAL).
func WithAutomationsPollInterval(d time.Duration) AppOption {
	return func(o *ApplicationConfig) { o.AutomationsPollInterval = d }
}

// WithAutomationsSkipApprovals sets AutomationsSkipApprovals
// (LOCALAI_AUTOMATIONS_SKIP_APPROVALS).
func WithAutomationsSkipApprovals(v bool) AppOption {
	return func(o *ApplicationConfig) { o.AutomationsSkipApprovals = v }
}

// BackendLogsConfig says how the logs of the backends are stored. The zero value
// stores them with the default limits.
type BackendLogsConfig struct {
	PersistDisabled bool
	MaxSizeMB       int
	RetentionDays   int
}

// Bounds of backend_logs_max_size_mb and backend_logs_retention_days.
const (
	MaxBackendLogsSizeMB        = 100_000
	MaxBackendLogsRetentionDays = 365
)

// WithBackendLogs sets how the logs of the backends are stored. A limit of 0
// keeps its default.
func WithBackendLogs(persist bool, maxSizeMB, retentionDays int) AppOption {
	return func(o *ApplicationConfig) {
		o.BackendLogs = BackendLogsConfig{PersistDisabled: !persist, MaxSizeMB: maxSizeMB, RetentionDays: retentionDays}
	}
}

func WithKeepPreviousVersions(v bool) AppOption {
	return func(o *ApplicationConfig) { o.KeepPreviousVersions = v }
}

func WithAutoUpgradeAddons(v bool) AppOption {
	return func(o *ApplicationConfig) { o.AutoUpgradeAddons = v }
}

func WithVRAMPersistentCache(v bool) AppOption {
	return func(o *ApplicationConfig) { o.VRAMPersistentCache = v }
}

func WithRequireBackendIntegrity(v bool) AppOption {
	return func(o *ApplicationConfig) { o.RequireBackendIntegrity = v }
}

func WithDisableBackendInstall(v bool) AppOption {
	return func(o *ApplicationConfig) { o.DisableBackendInstall = v }
}

func WithPreferDevelopmentBackends(v bool) AppOption {
	return func(o *ApplicationConfig) { o.PreferDevelopmentBackends = v }
}

func WithExternalBackend(name string, uri string) AppOption {
	return func(o *ApplicationConfig) {
		if o.ExternalGRPCBackends == nil {
			o.ExternalGRPCBackends = make(map[string]string)
		}
		o.ExternalGRPCBackends[name] = uri
	}
}

func WithCorsAllowOrigins(b string) AppOption {
	return func(o *ApplicationConfig) {
		o.CORSAllowOrigins = b
	}
}

func WithStringGalleries(galls string) AppOption {
	return func(o *ApplicationConfig) {
		if galls == "" {
			o.Galleries = []Gallery{}
			return
		}
		var galleries []Gallery
		if err := json.Unmarshal([]byte(galls), &galleries); err != nil {
			xlog.Error("failed loading galleries", "error", err)
		}
		o.Galleries = append(o.Galleries, galleries...)
	}
}

func WithBackendGalleries(galls string) AppOption {
	return func(o *ApplicationConfig) {
		if galls == "" {
			o.BackendGalleries = []Gallery{}
			return
		}
		var galleries []Gallery
		if err := json.Unmarshal([]byte(galls), &galleries); err != nil {
			xlog.Error("failed loading galleries", "error", err)
		}
		o.BackendGalleries = append(o.BackendGalleries, galleries...)
	}
}

func WithGalleries(galleries []Gallery) AppOption {
	return func(o *ApplicationConfig) {
		o.Galleries = append(o.Galleries, galleries...)
	}
}

func WithContext(ctx context.Context) AppOption {
	return func(o *ApplicationConfig) {
		o.Context = ctx
	}
}

// WithModelArtifactMaterializer injects the controller-only model acquisition capability.
func WithModelArtifactMaterializer(materializer ArtifactMaterializer) AppOption {
	return func(o *ApplicationConfig) {
		if materializer != nil {
			o.ModelArtifactMaterializer = materializer
		}
	}
}

// DefaultMaxConcurrentModelOperations is how many model operations run at
// once unless the setting says otherwise. Two lets an upgrade or install run
// beside a long download without a burst of parallel downloads.
const DefaultMaxConcurrentModelOperations = 2

// WithMaxConcurrentModelOperations sets how many model operations run at
// once. Values below 1 fall back to 1.
func WithMaxConcurrentModelOperations(n int) AppOption {
	return func(o *ApplicationConfig) { o.SetMaxConcurrentModelOperations(n) }
}

// SetMaxConcurrentModelOperations stores the limit, clamped to at least 1.
func (o *ApplicationConfig) SetMaxConcurrentModelOperations(n int) {
	if n < 1 {
		n = 1
	}
	o.MaxConcurrentModelOperations = n
	o.liveMaxModelOps.Store(int64(n))
}

// ModelOperationLimit returns how many model operations may run at once.
// It is safe to call while a runtime settings change is applied.
func (o *ApplicationConfig) ModelOperationLimit() int {
	if n := o.liveMaxModelOps.Load(); n >= 1 {
		return int(n)
	}
	if o.MaxConcurrentModelOperations >= 1 {
		return o.MaxConcurrentModelOperations
	}
	return 1
}

// WithMaxConcurrentBackendOperations sets how many backend operations run at
// once. Values below 1 fall back to 1.
func WithMaxConcurrentBackendOperations(n int) AppOption {
	return func(o *ApplicationConfig) {
		if n < 1 {
			n = 1
		}
		o.SetMaxConcurrentBackendOperations(n)
	}
}

// SetMaxConcurrentBackendOperations stores the limit, clamped to at least 1.
func (o *ApplicationConfig) SetMaxConcurrentBackendOperations(n int) {
	if n < 1 {
		n = 1
	}
	o.MaxConcurrentBackendOperations = n
	o.liveMaxBackendOps.Store(int64(n))
}

// BackendOperationLimit returns how many backend operations may run at once.
// It is safe to call while a runtime settings change is applied.
func (o *ApplicationConfig) BackendOperationLimit() int {
	if n := o.liveMaxBackendOps.Load(); n >= 1 {
		return int(n)
	}
	if o.MaxConcurrentBackendOperations >= 1 {
		return o.MaxConcurrentBackendOperations
	}
	return 1
}

func WithArtifactDownloadConcurrency(concurrency int) AppOption {
	return func(o *ApplicationConfig) {
		if concurrency < 1 {
			concurrency = modelartifacts.DefaultDownloadConcurrency
		}
		o.ArtifactDownloadConcurrency = concurrency
	}
}

// WithModelPreloadDisplay configures terminal rendering for model preload output.
func WithModelPreloadDisplay(renderMode string, disableColor bool) AppOption {
	return func(o *ApplicationConfig) {
		if renderMode != "" {
			o.ModelPreloadRenderMode = renderMode
		}
		o.DisableModelPreloadColor = disableColor
	}
}

func WithYAMLConfigPreload(configFile string) AppOption {
	return func(o *ApplicationConfig) {
		o.PreloadModelsFromPath = configFile
	}
}

func WithJSONStringPreload(configFile string) AppOption {
	return func(o *ApplicationConfig) {
		o.PreloadJSONModels = configFile
	}
}

func WithConfigFile(configFile string) AppOption {
	return func(o *ApplicationConfig) {
		o.ConfigFile = configFile
	}
}

// DefaultUploadLimitMB is the body limit, in MB, of every route that has no
// limit of its own, when the operator sets none.
const DefaultUploadLimitMB = 15

// UploadLimitSet reports whether the operator chose an upload limit. Zero
// means "not set", so a route with a larger limit of its own can keep it.
func (o *ApplicationConfig) UploadLimitSet() bool { return o.UploadLimitMB > 0 }

// GeneralUploadLimitMB is the body limit, in MB, of the routes that have no
// limit of their own: the operator's value, or the default.
func (o *ApplicationConfig) GeneralUploadLimitMB() int {
	if o.UploadLimitSet() {
		return o.UploadLimitMB
	}
	return DefaultUploadLimitMB
}

func WithUploadLimitMB(limit int) AppOption {
	return func(o *ApplicationConfig) {
		o.UploadLimitMB = limit
	}
}

// WithThreads sets the thread-count hint. 0 means "unset": the effective
// physical-core default is resolved in application.New() only after
// persisted runtime settings merge, so a file-saved value is not masked by
// an eager fallback (#10845).
func WithThreads(threads int) AppOption {
	return func(o *ApplicationConfig) {
		o.Threads = threads
	}
}

func WithContextSize(ctxSize int) AppOption {
	return func(o *ApplicationConfig) {
		o.ContextSize = ctxSize
	}
}

func WithLlamaCPPTunnelCallback(callback func(tunnels []string)) AppOption {
	return func(o *ApplicationConfig) {
		o.LlamaCPPTunnelCallback = callback
	}
}

func WithMLXTunnelCallback(callback func(tunnels []string)) AppOption {
	return func(o *ApplicationConfig) {
		o.MLXTunnelCallback = callback
	}
}

func WithF16(f16 bool) AppOption {
	return func(o *ApplicationConfig) {
		o.F16 = f16
	}
}

func WithDebug(debug bool) AppOption {
	return func(o *ApplicationConfig) {
		o.Debug = debug
	}
}

// WithTrustedProxies sets the proxies whose X-Forwarded-For is believed.
func WithTrustedProxies(list string) AppOption {
	return func(o *ApplicationConfig) {
		o.TrustedProxies = list
	}
}

// WithLogClient adds the peer address and user agent to the HTTP access log.
func WithLogClient(on bool) AppOption {
	return func(o *ApplicationConfig) {
		o.LogClient = on
	}
}

func WithTracingMaxItems(items int) AppOption {
	return func(o *ApplicationConfig) {
		o.TracingMaxItems = items
	}
}

func WithMaxConcurrentBackendRequests(requests int) AppOption {
	return func(o *ApplicationConfig) {
		if requests <= 0 {
			requests = DefaultMaxConcurrentBackendRequests
		}
		o.MaxConcurrentBackendRequests = requests
	}
}

func WithTracingMaxBodyBytes(bytes int) AppOption {
	return func(o *ApplicationConfig) {
		o.TracingMaxBodyBytes = bytes
	}
}

func WithGeneratedContentDir(generatedContentDir string) AppOption {
	return func(o *ApplicationConfig) {
		o.GeneratedContentDir = generatedContentDir
	}
}

func WithUploadDir(uploadDir string) AppOption {
	return func(o *ApplicationConfig) {
		o.UploadDir = uploadDir
	}
}

func WithDataPath(dataPath string) AppOption {
	return func(o *ApplicationConfig) {
		o.DataPath = dataPath
	}
}

// WithDisableStats turns off the billing recorder. CLI: --disable-stats.
func WithDisableStats(disable bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableStats = disable
	}
}

// WithTLSFingerprint records the fingerprint of the certificate of the API
// server. CLI: --tls-cert, --tls-key and --tls-self-signed.
func WithTLSFingerprint(fingerprint string) AppOption {
	return func(o *ApplicationConfig) {
		o.TLSFingerprint = fingerprint
	}
}

// WithMITMListen sets the address the cloudproxy MITM listener
// binds on. Empty = disabled. CLI: --mitm-listen.
func WithMITMListen(addr string) AppOption {
	return func(o *ApplicationConfig) {
		o.MITMListen = addr
	}
}

// WithMITMCADir sets the directory used to persist the MITM proxy
// CA cert + key. CLI: --mitm-ca-dir.
func WithMITMCADir(dir string) AppOption {
	return func(o *ApplicationConfig) {
		o.MITMCADir = dir
	}
}

// WithPIIDefaultDetectors sets the instance-wide default PII/secret detector
// model names applied to any PII-enabled model (chiefly cloud-proxy / MITM
// models) that names no pii.detectors of its own. CLI/env:
// LOCALAI_PII_DEFAULT_DETECTORS. Empty leaves the value to
// runtime_settings.json / the Middleware UI; a non-empty value takes
// precedence over the file (env > file).
func WithPIIDefaultDetectors(detectors []string) AppOption {
	return func(o *ApplicationConfig) {
		o.PIIDefaultDetectors = detectors
	}
}

func WithDynamicConfigDir(dynamicConfigsDir string) AppOption {
	return func(o *ApplicationConfig) {
		o.DynamicConfigsDir = dynamicConfigsDir
	}
}

func WithDynamicConfigDirPollInterval(interval time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.DynamicConfigsDirPollInterval = interval
	}
}

func WithApiKeys(apiKeys []string) AppOption {
	return func(o *ApplicationConfig) {
		o.ApiKeys = apiKeys
	}
}

func WithOpenResponsesStoreTTL(ttl time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.OpenResponsesStoreTTL = ttl
	}
}

func WithEnforcedPredownloadScans(enforced bool) AppOption {
	return func(o *ApplicationConfig) {
		o.EnforcePredownloadScans = enforced
	}
}

func WithOpaqueErrors(opaque bool) AppOption {
	return func(o *ApplicationConfig) {
		o.OpaqueErrors = opaque
	}
}

func WithLoadToMemory(models []string) AppOption {
	return func(o *ApplicationConfig) {
		o.LoadToMemory = models
	}
}

func WithSubtleKeyComparison(subtle bool) AppOption {
	return func(o *ApplicationConfig) {
		o.UseSubtleKeyComparison = subtle
	}
}

func WithDisableApiKeyRequirementForHttpGet(required bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableApiKeyRequirementForHttpGet = required
	}
}

func WithAPIAddress(address string) AppOption {
	return func(o *ApplicationConfig) {
		o.APIAddress = address
	}
}

var DisableMetricsEndpoint AppOption = func(o *ApplicationConfig) {
	o.DisableMetrics = true
}

func WithHttpGetExemptedEndpoints(endpoints []string) AppOption {
	return func(o *ApplicationConfig) {
		o.HttpGetExemptedEndpoints = []*regexp.Regexp{}
		for _, epr := range endpoints {
			r, err := regexp.Compile(epr)
			if err == nil && r != nil {
				o.HttpGetExemptedEndpoints = append(o.HttpGetExemptedEndpoints, r)
			} else {
				xlog.Warn("Error while compiling HTTP Get Exemption regex, skipping this entry.", "error", err, "regex", epr)
			}
		}
	}
}

// Agent Pool options

var DisableCollections = func(o *ApplicationConfig) {
	o.Collections.Enabled = false
}

func WithCollectionsAPIURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.APIURL = url
	}
}

func WithCollectionsAPIKey(key string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.APIKey = key
	}
}

func WithCollectionsDefaultModel(model string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.DefaultModel = model
	}
}

func WithCollectionsStateDir(dir string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.StateDir = dir
	}
}

func WithCollectionsVectorEngine(engine string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.VectorEngine = engine
	}
}

func WithCollectionsEmbeddingModel(model string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.EmbeddingModel = model
	}
}

func WithCollectionsRerankerModel(model string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.RerankerModel = model
	}
}

func WithCollectionsDatabaseURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.DatabaseURL = url
	}
}

func WithCollectionsMaxChunkingSize(size int) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.MaxChunkingSize = size
	}
}

func WithCollectionsChunkOverlap(overlap int) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.ChunkOverlap = overlap
	}
}

func WithCollectionsCollectionDBPath(path string) AppOption {
	return func(o *ApplicationConfig) {
		o.Collections.CollectionDBPath = path
	}
}

// Auth options

func WithAuthEnabled(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.Enabled = enabled
	}
}

func WithAuthDatabaseURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.DatabaseURL = url
	}
}

// WithAuthDatabaseMaxConns limits the open connections to PostgreSQL.
func WithAuthDatabaseMaxConns(n int) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.DatabaseMaxConns = n
	}
}

func WithAuthGitHubClientID(clientID string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.GitHubClientID = clientID
	}
}

func WithAuthGitHubClientSecret(clientSecret string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.GitHubClientSecret = clientSecret
	}
}

func WithExternalBaseURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.ExternalBaseURL = url
	}
}

func WithAuthAdminEmail(email string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.AdminEmail = email
	}
}

func WithAuthLegacyOwnerEmail(email string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.LegacyOwnerEmail = email
	}
}

func WithAuthRegistrationMode(mode string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.RegistrationMode = mode
	}
}

// WithAuthLinkVerifiedEmail lets a first OAuth/OIDC sign-in with a verified
// email sign in to the local account with that email.
func WithAuthLinkVerifiedEmail(link bool) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.LinkVerifiedEmail = link
	}
}

// WithAuthGitHubAllowedOrgs limits GitHub sign-in to active members of at
// least one of the given orgs. Names are case-insensitive.
func WithAuthGitHubAllowedOrgs(orgs []string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.GitHubAllowedOrgs = orgs
	}
}

func WithAuthDisableLocalAuth(disable bool) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.DisableLocalAuth = disable
	}
}

func WithAuthOIDCIssuer(issuer string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.OIDCIssuer = issuer
	}
}

func WithAuthOIDCClientID(clientID string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.OIDCClientID = clientID
	}
}

func WithAuthOIDCClientSecret(clientSecret string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.OIDCClientSecret = clientSecret
	}
}

func WithAuthAPIKeyHMACSecret(secret string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.APIKeyHMACSecret = secret
	}
}

func WithAuthDefaultAPIKeyExpiry(expiry string) AppOption {
	return func(o *ApplicationConfig) {
		o.Auth.DefaultAPIKeyExpiry = expiry
	}
}

// WithLegacyNavigation brings the old sidebar back without a rebuild. The UI
// reads it from /api/features. It is a rollback switch and is removed one
// release after the add-on navigation ships.
func WithLegacyNavigation(on bool) AppOption {
	return func(o *ApplicationConfig) {
		o.LegacyNavigation = on
	}
}

// DisableChats, DisableTriggers and DisableConnectors are the options of the
// operator switches LOCALAI_DISABLE_CHATS, LOCALAI_DISABLE_TRIGGERS and
// LOCALAI_DISABLE_CONNECTORS.
var (
	DisableChats      = func(o *ApplicationConfig) { o.DisableChats = true }
	DisableTriggers   = func(o *ApplicationConfig) { o.DisableTriggers = true }
	DisableConnectors = func(o *ApplicationConfig) { o.DisableConnectors = true }
	// DisableLocalAIAdminByDeprecatedOption is the option of the deprecated
	// LOCALAI_DISABLE_ASSISTANT: it maps to chats_localai_admin=false.
	DisableLocalAIAdminByDeprecatedOption = func(o *ApplicationConfig) {
		o.DisableChatsLocalAIAdmin = true
		o.AdminOffByDeprecatedOption = true
	}
	// DisableConnectorTalkback is the option of LOCALAI_DISABLE_CONNECTOR_TALKBACK.
	DisableConnectorTalkback = func(o *ApplicationConfig) { o.DisableConnectorTalkback = true }
	// SkipBindingCapsMigration is the option of LOCALAI_SKIP_BINDING_CAPS_MIGRATION.
	SkipBindingCapsMigration = func(o *ApplicationConfig) { o.SkipBindingCapsMigration = true }
)

// WithAgentJobRetentionDays sets how long finished agent jobs are kept.
func WithAgentJobRetentionDays(days int) AppOption {
	return func(o *ApplicationConfig) { o.AgentJobRetentionDays = days }
}

// WithMCPCIJobTimeout sets the longest an agent job may run.
func WithMCPCIJobTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) { o.MCPCIJobTimeout = d }
}

// WithTriggerRunRetention sets how many finished runs are kept for each
// trigger, and for how many days.
func WithTriggerRunRetention(keep, days int) AppOption {
	return func(o *ApplicationConfig) { o.TriggerRunKeep, o.TriggerRunRetentionDays = keep, days }
}

// WithUpgradeRunRetention sets how many finished upgrade runs are kept, and
// for how many days.
func WithUpgradeRunRetention(keep, days int) AppOption {
	return func(o *ApplicationConfig) { o.UpgradeRunKeep, o.UpgradeRunRetentionDays = keep, days }
}

// Defaults of the agent jobs.
const (
	DefaultAgentJobRetentionDays = 30
	DefaultMCPCIJobTimeout       = 10 * time.Minute
)

// WithChatsModelLoadWait sets how long a chat turn waits for a model that is
// still loading.
func WithChatsModelLoadWait(d time.Duration) AppOption {
	return func(o *ApplicationConfig) { o.ChatsModelLoadWait = d }
}

// WithChatsAutoResume sets whether the server resumes interrupted chat turns
// by itself.
func WithChatsAutoResume(on bool) AppOption {
	return func(o *ApplicationConfig) { o.ChatsAutoResume = on }
}

// WithChatsHostExec sets who gets the chats' built-in bash: off, ask or on.
func WithChatsHostExec(mode string) AppOption {
	return func(o *ApplicationConfig) {
		o.SetChatsHostExec(mode)
	}
}

// WithMCPStdio sets who may save and start stdio MCP servers: off, admin or on.
func WithMCPStdio(mode string) AppOption {
	return func(o *ApplicationConfig) { o.SetMCPStdio(mode) }
}

// WithDisableSharedPages turns off the pages of shared folders.
func WithDisableSharedPages(disabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableSharedPages = disabled
	}
}

// WithDisableUserPageShares turns off the pages that people share.
func WithDisableUserPageShares(disabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisableUserPageShares = disabled
	}
}

// WithDisablePageArea turns off the page area of Home.
func WithDisablePageArea(disabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.DisablePageArea = disabled
	}
}

// WithExposeNodeHeader enables the X-LocalAI-Node response header on
// inference endpoints. Default off; the node ID reveals internal cluster
// topology and is opt-in for that reason.
func WithExposeNodeHeader(enabled bool) AppOption {
	return func(o *ApplicationConfig) {
		o.ExposeNodeHeader = enabled
	}
}

// ToConfigLoaderOptions returns a slice of ConfigLoader Option.
// Some options defined at the application level are going to be passed as defaults for
// all the configuration for the models.
// This includes for instance the context size or the number of threads.
// If a model doesn't set configs directly to the config model file
// it will use the defaults defined here.
func (o *ApplicationConfig) ToConfigLoaderOptions() []ConfigLoaderOption {
	return []ConfigLoaderOption{
		LoadOptionContextSize(o.ContextSize),
		LoadOptionDebug(o.Debug),
		LoadOptionF16(o.F16),
		LoadOptionThreads(o.Threads),
		ModelPath(o.SystemState.Model.ModelsPath),
		LoadOptionGalleryFiles(o.Galleries...),
		// Select later YAML/default phases; early phases use WithReloadDiagnostics
		// at loader construction so callbacks retain their original execution point.
		LoadOptionDiagnostics(o.DiagnosticsRecorder),
	}
}

// ToRuntimeSettings converts ApplicationConfig to RuntimeSettings for API
// responses and JSON serialization. Field coverage comes entirely from the
// runtimeSettingsFields registry (runtime_settings_registry.go).
func (o *ApplicationConfig) ToRuntimeSettings() RuntimeSettings {
	var s RuntimeSettings
	for _, f := range runtimeSettingsFields {
		f.snapshot(o, &s)
	}
	return s
}

// ApplyRuntimeSettings applies RuntimeSettings to ApplicationConfig (the
// live POST /api/settings path). Only non-nil fields are applied. Returns
// true when legacy service-reconfiguration fields were accepted (see each
// row's restartRequired flag in runtimeSettingsFields). The settings endpoint
// consumes this as a watchdog reconfiguration signal, not a server restart.
func (o *ApplicationConfig) ApplyRuntimeSettings(settings *RuntimeSettings) (requireRestart bool) {
	if settings == nil {
		return false
	}
	defer o.keepAdminOffByOperator()
	for _, f := range runtimeSettingsFields {
		if f.snapshotOnly || !f.isSet(settings) {
			continue
		}
		if f.apply(o, settings) && f.requiresRestart {
			requireRestart = true
		}
	}
	// The React Settings "Enable Watchdog" master toggle manages only the
	// idle/busy checks - watchdog_enabled is vestigial in that UI. Whenever
	// either idle/busy field is present in the body, derive the run-state
	// from idle||busy so a cold enable starts the watchdog and a full
	// disable stops it, instead of trusting the stale watchdog_enabled the
	// UI never updates. An API client posting only watchdog_enabled
	// (idle/busy absent) keeps its explicit value. (#9125)
	if settings.WatchdogIdleEnabled != nil || settings.WatchdogBusyEnabled != nil {
		o.WatchDog = o.WatchDogIdle || o.WatchDogBusy
	}
	// The memory reclaimer needs the watchdog run loop.
	if settings.MemoryReclaimerEnabled != nil && *settings.MemoryReclaimerEnabled {
		o.WatchDog = true
	}
	// VRAM budget live-apply: a cross-cutting process-global side effect
	// (xsysinfo), kept out of the registry row like the watchdog/reclaimer
	// invariants above - rows only own config members. An empty string
	// clears the cap; a malformed value is rejected by the settings
	// endpoint, but stay fail-open here too so a bad persisted value
	// cannot wedge apply.
	if settings.VRAMBudget != nil {
		if b, err := vrambudget.Parse(o.VRAMBudget); err == nil {
			xsysinfo.SetDefaultVRAMBudget(b)
		}
	}
	if settings.ArtifactDownloadConcurrency != nil {
		if configurable, ok := o.ModelArtifactMaterializer.(interface{ SetDownloadConcurrency(int) }); ok {
			configurable.SetDownloadConcurrency(o.ArtifactDownloadConcurrency)
		}
	}
	// Note: ApiKeys need env-merge handling (MergeAPIKeys) - done by the
	// caller, because the env-provided keys live on the startup config.
	return requireRestart
}

// func WithMetrics(meter *metrics.Metrics) AppOption {
// 	return func(o *StartupOptions) {
// 		o.Metrics = meter
// 	}
// }

// keepAdminOffByOperator puts the admin tool group back off when the operator
// switched it off with the deprecated flag or variable. An explicit disable
// must not fail open because a stored or posted chats_localai_admin=true says
// otherwise.
func (o *ApplicationConfig) keepAdminOffByOperator() {
	if o.AdminOffByDeprecatedOption {
		o.DisableChatsLocalAIAdmin = true
	}
}

// WithRouterDecisionLog retains routing decisions independently of billing stats.
func WithRouterDecisionLog(enabled bool) AppOption {
	return func(o *ApplicationConfig) { o.RouterDecisionLog = enabled }
}

// WithDiagnosticsRecorder installs the optional startup-only timing recorder.
func WithDiagnosticsRecorder(r *diagnostics.Recorder) AppOption {
	return func(o *ApplicationConfig) { o.DiagnosticsRecorder = r }
}

// DefaultChatsMaxIterations is the step limit of a chat turn when
// chats_max_iterations is not set. Multi-step work (read files, run commands,
// write a result) often needs a few dozen rounds of tool calls.
const DefaultChatsMaxIterations = 40

// MaxChatsMaxIterations is the highest step limit chats_max_iterations takes.
const MaxChatsMaxIterations = 500

// Bounds and defaults of the loop settings of the chats.
const (
	MinChatsLoopInterval        = 30 * time.Second
	MaxChatsLoopInterval        = 24 * time.Hour
	DefaultChatsLoopMinInterval = time.Minute
	DefaultChatsLoopMaxRuns     = 100
	MaxChatsLoopMaxRuns         = 10000
	DefaultChatsLoopMaxPerChat  = 3
	MaxChatsLoopMaxPerChat      = 20
	DefaultChatsLoopMaxPerUser  = 10
	MaxChatsLoopMaxPerUser      = 200
	DefaultChatsLoopDailyRuns   = 200
	MaxChatsLoopDailyRuns       = 100000
	// The same as loops.DefaultDailyScriptChecks and loops.MaxDailyScriptChecks.
	DefaultChatsLoopDailyScriptChecks = 1500
	MaxChatsLoopDailyScriptChecks     = 100000
)

// EffectiveChatsLoopMinInterval is chats_loop_min_interval as it applies now.
func (o *ApplicationConfig) EffectiveChatsLoopMinInterval() time.Duration {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	if d := o.ChatsLoopMinInterval; d >= MinChatsLoopInterval && d <= MaxChatsLoopInterval {
		return d
	}
	return DefaultChatsLoopMinInterval
}

// inRange is n when it is from 1 to hi, else def.
func inRange(n, hi, def int) int {
	if n >= 1 && n <= hi {
		return n
	}
	return def
}

// EffectiveChatsLoopMaxRuns is chats_loop_max_runs as it applies now.
func (o *ApplicationConfig) EffectiveChatsLoopMaxRuns() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsLoopMaxRuns, MaxChatsLoopMaxRuns, DefaultChatsLoopMaxRuns)
}

// EffectiveChatsLoopMaxPerChat is chats_loop_max_per_chat as it applies now.
func (o *ApplicationConfig) EffectiveChatsLoopMaxPerChat() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsLoopMaxPerChat, MaxChatsLoopMaxPerChat, DefaultChatsLoopMaxPerChat)
}

// EffectiveChatsLoopMaxPerUser is chats_loop_max_per_user as it applies now.
func (o *ApplicationConfig) EffectiveChatsLoopMaxPerUser() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsLoopMaxPerUser, MaxChatsLoopMaxPerUser, DefaultChatsLoopMaxPerUser)
}

// EffectiveChatsLoopDailyRuns is chats_loop_daily_runs as it applies now.
func (o *ApplicationConfig) EffectiveChatsLoopDailyRuns() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsLoopDailyRuns, MaxChatsLoopDailyRuns, DefaultChatsLoopDailyRuns)
}

// EffectiveChatsLoopDailyScriptChecks is chats_loop_daily_script_checks as it
// applies now.
func (o *ApplicationConfig) EffectiveChatsLoopDailyScriptChecks() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsLoopDailyScriptChecks, MaxChatsLoopDailyScriptChecks, DefaultChatsLoopDailyScriptChecks)
}

// Bounds and defaults of the trigger settings of the chats.
const (
	MinChatsTriggerRunLimit        = time.Minute
	MaxChatsTriggerRunLimit        = 24 * time.Hour
	DefaultChatsTriggerRunLimit    = 15 * time.Minute
	DefaultChatsTriggerMaxPerUser  = 50
	MaxChatsTriggerMaxPerUser      = 1000
	DefaultChatsTriggerMaxDailyCap = 1000
	MaxChatsTriggerMaxDailyCap     = 1000
)

// EffectiveChatsTriggerRunLimit is chats_trigger_run_limit as it applies now:
// the longest one run of a trigger may take.
func (o *ApplicationConfig) EffectiveChatsTriggerRunLimit() time.Duration {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	if d := o.ChatsTriggerRunLimit; d >= MinChatsTriggerRunLimit && d <= MaxChatsTriggerRunLimit {
		return d
	}
	return DefaultChatsTriggerRunLimit
}

// EffectiveChatsTriggerMaxPerUser is chats_trigger_max_per_user as it applies now.
func (o *ApplicationConfig) EffectiveChatsTriggerMaxPerUser() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsTriggerMaxPerUser, MaxChatsTriggerMaxPerUser, DefaultChatsTriggerMaxPerUser)
}

// EffectiveChatsTriggerMaxDailyCap is chats_trigger_max_daily_cap as it
// applies now: the most runs a day that one trigger may be set to.
func (o *ApplicationConfig) EffectiveChatsTriggerMaxDailyCap() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsTriggerMaxDailyCap, MaxChatsTriggerMaxDailyCap, DefaultChatsTriggerMaxDailyCap)
}

// Bounds and defaults of the limits of the agent runs of add-ons.
const (
	DefaultChatsAddonRunsPerHour = 120
	MaxChatsAddonRunsPerHour     = 1000
	DefaultChatsAddonRunsAtOnce  = 4
	MaxChatsAddonRunsAtOnce      = 32

	// The server-wide limit of runs of saved agents at once, whatever starts
	// them.
	DefaultChatsAgentRunsAtOnce = 32
	MaxChatsAgentRunsAtOnce     = 1000

	DefaultChatsAddonToolCallsPerHour = 600
	MaxChatsAddonToolCallsPerHour     = 10000
	DefaultChatsAddonToolCallsAtOnce  = 4
	MaxChatsAddonToolCallsAtOnce      = 32

	DefaultChatsMCPResultMaxFiles = 10
	MaxChatsMCPResultMaxFiles     = 100
	// A result is held in memory while its files are saved.
	DefaultChatsMCPResultMaxMB = 64
	MaxChatsMCPResultMaxMB     = 1024

	DefaultChatsMCPResultTotalMB = 1024
	MaxChatsMCPResultTotalMB     = 102400
)

// EffectiveChatsMCPResultMaxFiles is chats_mcp_result_max_files as it applies
// now: the most files kept from one result of a connector tool.
func (o *ApplicationConfig) EffectiveChatsMCPResultMaxFiles() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsMCPResultMaxFiles, MaxChatsMCPResultMaxFiles, DefaultChatsMCPResultMaxFiles)
}

// EffectiveChatsMCPResultMaxMB is chats_mcp_result_max_mb as it applies now:
// the most MiB of files kept from one result of a connector tool.
func (o *ApplicationConfig) EffectiveChatsMCPResultMaxMB() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsMCPResultMaxMB, MaxChatsMCPResultMaxMB, DefaultChatsMCPResultMaxMB)
}

// EffectiveChatsMCPResultTotalMB is chats_mcp_result_total_mb as it applies
// now: the most MiB of files of connector tools that one chat holds.
func (o *ApplicationConfig) EffectiveChatsMCPResultTotalMB() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsMCPResultTotalMB, MaxChatsMCPResultTotalMB, DefaultChatsMCPResultTotalMB)
}

// EffectiveChatsAddonToolCallsPerHour is chats_addon_tool_calls_per_hour as it
// applies now: the most tool calls one delegation to an add-on may make in an
// hour.
func (o *ApplicationConfig) EffectiveChatsAddonToolCallsPerHour() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsAddonToolCallsPerHour, MaxChatsAddonToolCallsPerHour, DefaultChatsAddonToolCallsPerHour)
}

// EffectiveChatsAddonToolCallsAtOnce is chats_addon_tool_calls_at_once as it
// applies now.
func (o *ApplicationConfig) EffectiveChatsAddonToolCallsAtOnce() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsAddonToolCallsAtOnce, MaxChatsAddonToolCallsAtOnce, DefaultChatsAddonToolCallsAtOnce)
}

// EffectiveChatsAddonRunsPerHour is chats_addon_runs_per_hour as it applies
// now: the most agent runs one delegation to an add-on may start in an hour.
func (o *ApplicationConfig) EffectiveChatsAddonRunsPerHour() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsAddonRunsPerHour, MaxChatsAddonRunsPerHour, DefaultChatsAddonRunsPerHour)
}

// EffectiveChatsAddonRunsAtOnce is chats_addon_runs_at_once as it applies now.
func (o *ApplicationConfig) EffectiveChatsAddonRunsAtOnce() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsAddonRunsAtOnce, MaxChatsAddonRunsAtOnce, DefaultChatsAddonRunsAtOnce)
}

// EffectiveChatsAgentRunsAtOnce is chats_agent_runs_at_once as it applies now:
// the most runs of saved agents that may go at once on this server.
func (o *ApplicationConfig) EffectiveChatsAgentRunsAtOnce() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	return inRange(o.ChatsAgentRunsAtOnce, MaxChatsAgentRunsAtOnce, DefaultChatsAgentRunsAtOnce)
}

// Bounds of chats_index_max_text_bytes.
const (
	MinChatsIndexMaxTextBytes     = 64 << 10
	MaxChatsIndexMaxTextBytes     = 16 << 20
	DefaultChatsIndexMaxTextBytes = 2 << 20
)

// EffectiveChatsIndexMaxTextBytes is the text cap of one indexed file that
// applies: the setting, or the default when it is unset or out of range.
func (o *ApplicationConfig) EffectiveChatsIndexMaxTextBytes() int {
	if n := o.ChatsIndexMaxTextBytes; n >= MinChatsIndexMaxTextBytes && n <= MaxChatsIndexMaxTextBytes {
		return n
	}
	return DefaultChatsIndexMaxTextBytes
}

// Bounds and defaults of the limits of "Extract here".
const (
	MinChatsExtractMaxBytes     int64 = 1 << 20
	MaxChatsExtractMaxBytes     int64 = 64 << 30
	DefaultChatsExtractMaxBytes int64 = 1 << 30

	MinChatsExtractMaxEntries     = 1
	MaxChatsExtractMaxEntries     = 1000000
	DefaultChatsExtractMaxEntries = 20000
)

// EffectiveChatsExtractMaxBytes is the most bytes one archive may expand to:
// the setting, or the default when it is unset or out of range.
func (o *ApplicationConfig) EffectiveChatsExtractMaxBytes() int64 {
	if n := o.ChatsExtractMaxBytes; n >= MinChatsExtractMaxBytes && n <= MaxChatsExtractMaxBytes {
		return n
	}
	return DefaultChatsExtractMaxBytes
}

// EffectiveChatsExtractMaxEntries is the most entries one archive may have:
// the setting, or the default when it is unset or out of range.
func (o *ApplicationConfig) EffectiveChatsExtractMaxEntries() int {
	if n := o.ChatsExtractMaxEntries; n >= MinChatsExtractMaxEntries && n <= MaxChatsExtractMaxEntries {
		return n
	}
	return DefaultChatsExtractMaxEntries
}

// Default and bounds of chats_addon_tool_limit, the most add-on tools one chat
// is offered. Every tool schema is sent to the model on every turn, so a high
// limit costs context and makes the model choose worse; the floor keeps room
// for the tools that replace built-in ones (shell, web) and a few add-ons.
// Each add-on is also limited to 32 tools, whatever this setting says.
const (
	DefaultChatsAddonToolLimit = 64
	MinChatsAddonToolLimit     = 16
	MaxChatsAddonToolLimit     = 256
)

func (o *ApplicationConfig) setChatsAddonToolLimit(v int) {
	o.chatsLimitsMu.Lock()
	o.ChatsAddonToolLimit = v
	o.chatsLimitsMu.Unlock()
}

// EffectiveChatsAddonToolLimit is chats_addon_tool_limit as it applies now.
func (o *ApplicationConfig) EffectiveChatsAddonToolLimit() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	if o.ChatsAddonToolLimit < MinChatsAddonToolLimit || o.ChatsAddonToolLimit > MaxChatsAddonToolLimit {
		return DefaultChatsAddonToolLimit
	}
	return o.ChatsAddonToolLimit
}

// DefaultChatsEgressAuditDays is how long the Sandbox network audit keeps a
// line while chats_egress_audit_days is unset.
const DefaultChatsEgressAuditDays = 30

// setChatsEgressAuditDays stores chats_egress_audit_days under the lock that
// the prune goroutine's reads take.
func (o *ApplicationConfig) setChatsEgressAuditDays(v int) {
	o.chatsLimitsMu.Lock()
	o.ChatsEgressAuditDays = v
	o.chatsLimitsMu.Unlock()
}

// EffectiveChatsEgressAuditDays is chats_egress_audit_days as it applies now.
func (o *ApplicationConfig) EffectiveChatsEgressAuditDays() int {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	if o.ChatsEgressAuditDays < 1 || o.ChatsEgressAuditDays > 365 {
		return DefaultChatsEgressAuditDays
	}
	return o.ChatsEgressAuditDays
}

// Defaults and bounds of worker_history_retention_days and
// worker_history_daily_retention_days.
const (
	DefaultWorkerHistoryDays      = 7
	DefaultWorkerHistoryDailyDays = 90
	MaxWorkerHistoryDays          = 90
)

func (o *ApplicationConfig) setWorkerHistoryRetentionDays(v int) {
	o.chatsLimitsMu.Lock()
	o.WorkerHistoryRetentionDays = v
	o.chatsLimitsMu.Unlock()
}

func (o *ApplicationConfig) setWorkerHistoryDailyRetentionDays(v int) {
	o.chatsLimitsMu.Lock()
	o.WorkerHistoryDailyRetentionDays = v
	o.chatsLimitsMu.Unlock()
}

// EffectiveWorkerHistoryRetention is the days that the 5-minute and the daily
// rows of the worker history are kept now.
func (o *ApplicationConfig) EffectiveWorkerHistoryRetention() (intervalDays, dailyDays int) {
	o.chatsLimitsMu.RLock()
	defer o.chatsLimitsMu.RUnlock()
	intervalDays, dailyDays = o.WorkerHistoryRetentionDays, o.WorkerHistoryDailyRetentionDays
	if intervalDays < 1 || intervalDays > MaxWorkerHistoryDays {
		intervalDays = DefaultWorkerHistoryDays
	}
	if dailyDays < 1 || dailyDays > MaxWorkerHistoryDays {
		dailyDays = DefaultWorkerHistoryDailyDays
	}
	return intervalDays, dailyDays
}

// WithWorkerHistoryRetention sets the retention of the worker history in days.
// 0 keeps the default.
func WithWorkerHistoryRetention(intervalDays, dailyDays int) AppOption {
	return func(o *ApplicationConfig) {
		o.WorkerHistoryRetentionDays, o.WorkerHistoryDailyRetentionDays = intervalDays, dailyDays
	}
}

// Defaults and bounds of chats_goal_max_turns and chats_goal_max_steps.
const (
	DefaultChatsGoalMaxTurns = 20
	MaxChatsGoalMaxTurns     = 200
	DefaultChatsGoalMaxSteps = 400
	MaxChatsGoalMaxSteps     = 10000
)

// EffectiveChatsGoalMaxTurns is chats_goal_max_turns as it applies now.
func (o *ApplicationConfig) EffectiveChatsGoalMaxTurns() int {
	if o.ChatsGoalMaxTurns < 1 || o.ChatsGoalMaxTurns > MaxChatsGoalMaxTurns {
		return DefaultChatsGoalMaxTurns
	}
	return o.ChatsGoalMaxTurns
}

// EffectiveChatsGoalMaxSteps is chats_goal_max_steps as it applies now.
func (o *ApplicationConfig) EffectiveChatsGoalMaxSteps() int {
	if o.ChatsGoalMaxSteps < 1 || o.ChatsGoalMaxSteps > MaxChatsGoalMaxSteps {
		return DefaultChatsGoalMaxSteps
	}
	return o.ChatsGoalMaxSteps
}

// EffectiveChatsMaxIterations is chats_max_iterations as it applies now.
func (o *ApplicationConfig) EffectiveChatsMaxIterations() int {
	if o.ChatsMaxIterations < 1 || o.ChatsMaxIterations > MaxChatsMaxIterations {
		return DefaultChatsMaxIterations
	}
	return o.ChatsMaxIterations
}

// BrandingAssetURL returns the URL clients should use for an uploaded
// branding asset of the given kind, or defaultURL when file is empty.
//
// The asset route is a fixed path that browsers cache, so a replacement
// upload would keep showing the old image. The URL therefore carries a
// version derived from the stored file's modification time; every upload
// changes it and forces a fresh fetch.
func (o *ApplicationConfig) BrandingAssetURL(kind, file, defaultURL string) string {
	if file == "" {
		return defaultURL
	}
	url := "/branding/asset/" + kind
	if o.DynamicConfigsDir == "" || strings.ContainsAny(file, "/\\") {
		return url
	}
	info, err := os.Stat(filepath.Join(o.DynamicConfigsDir, "branding", file))
	if err != nil {
		return url
	}
	return url + "?v=" + strconv.FormatInt(info.ModTime().UnixNano(), 36)
}

func WithDefaultLanguage(lang string) AppOption {
	return func(o *ApplicationConfig) {
		o.Branding.DefaultLanguage = lang
	}
}

// WithVoiceProfileUserLimits sets how many voice profiles, and how many bytes
// of reference audio, one user who is not an administrator may own. Zero means
// no limit. CLI: --voice-profiles-per-user, --voice-profile-bytes-per-user.
func WithVoiceProfileUserLimits(profiles int, bytes int64) AppOption {
	return func(o *ApplicationConfig) {
		o.VoiceProfilesPerUser = profiles
		o.VoiceProfileBytesPerUser = bytes
	}
}

func WithSMTPHost(v string) AppOption { return func(o *ApplicationConfig) { o.Auth.SMTP.Host = v } }
func WithSMTPPort(v int) AppOption    { return func(o *ApplicationConfig) { o.Auth.SMTP.Port = v } }
func WithSMTPUser(v string) AppOption { return func(o *ApplicationConfig) { o.Auth.SMTP.User = v } }
func WithSMTPPassword(v string) AppOption {
	return func(o *ApplicationConfig) { o.Auth.SMTP.Password = v }
}
func WithSMTPFrom(v string) AppOption { return func(o *ApplicationConfig) { o.Auth.SMTP.From = v } }
func WithSMTPTLS(v string) AppOption  { return func(o *ApplicationConfig) { o.Auth.SMTP.TLS = v } }
