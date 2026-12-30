package config

import (
	"cmp"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/mudler/xlog"
)

// DistributedConfig holds configuration for horizontal scaling mode.
// When Enabled is true, PostgreSQL is required. NATS is needed only while the
// cluster runs on the NATS carrier.
type DistributedConfig struct {
	Enabled    bool   // --distributed / LOCALAI_DISTRIBUTED
	InstanceID string // --instance-id / LOCALAI_INSTANCE_ID (auto-generated UUID if empty)
	// InstanceIDGenerated is set when the ID above was generated at startup. A generated
	// ID changes on every start, so on-disk state must not be keyed by it.
	InstanceIDGenerated bool
	// PeerAddress is the host and port at which the other frontends dial this
	// one, to reach a worker tunnel that this one holds. Empty means that the
	// address is found from the route to the database. LOCALAI_PEER_ADDRESS.
	PeerAddress string
	// PeerTLS makes this frontend dial the other frontends over wss. They must sit
	// behind TLS at the address that they publish. LOCALAI_PEER_TLS.
	PeerTLS bool
	// PeerTLSCA is a PEM file with the certificate authority that signs the
	// certificate of the other frontends. Empty uses the system roots.
	// LOCALAI_PEER_TLS_CA.
	PeerTLSCA string
	// NatsURL is the NATS server of a deployment that has one. A deployment with
	// no URL broadcasts over PostgreSQL, and its workers hold the tunnel. The URL
	// is copied into the cluster settings when none is stored there, and the
	// cluster setting wins afterwards, so that every replica uses the same one.
	NatsURL           string // --nats-url / LOCALAI_NATS_URL
	StorageURL        string // --storage-url / LOCALAI_STORAGE_URL (S3 endpoint)
	RegistrationToken string // --registration-token / LOCALAI_REGISTRATION_TOKEN (required token for node registration)
	// RegistrationRequireAuth fails startup when distributed mode is enabled but
	// RegistrationToken is empty. The default (false) keeps the historical
	// fail-open behavior with a loud warning; production should set it so the
	// node-register endpoints and the worker file-transfer server cannot run
	// unauthenticated. Mirrors NatsRequireAuth for the NATS bus.
	RegistrationRequireAuth bool // LOCALAI_REGISTRATION_REQUIRE_AUTH
	// RequireAuth is the umbrella switch (LOCALAI_DISTRIBUTED_REQUIRE_AUTH) for
	// distributed-mode auth: when true it implies BOTH NatsRequireAuth and
	// RegistrationRequireAuth, so a single knob locks down the bus and the
	// registration/file-transfer layer together. The granular flags remain
	// available to enforce just one layer.
	RequireAuth      bool // LOCALAI_DISTRIBUTED_REQUIRE_AUTH
	AutoApproveNodes bool // --auto-approve-nodes / LOCALAI_AUTO_APPROVE_NODES (skip admin approval for new workers)
	// SharedModels asserts that every node (frontend and workers) mounts the
	// SAME models directory at the SAME path (e.g. a shared volume, as in
	// docker-compose.distributed.yaml). When true, the router skips staging
	// model files to workers entirely: the frontend's absolute model paths are
	// already valid on the worker, so re-uploading them into a per-model
	// subdirectory only re-downloads what is already present (#10556). Default
	// false preserves the historical per-node staging behavior.
	SharedModels bool // --distributed-shared-models / LOCALAI_DISTRIBUTED_SHARED_MODELS

	// ChatWorkers sends the turns of the unattended chat runs (triggers, jobs,
	// connector messages) to chat workers. With none listening a turn runs on
	// this frontend.
	ChatWorkers bool // --distributed-chat-workers / LOCALAI_DISTRIBUTED_CHAT_WORKERS
	// ChatWorker makes this instance a chat worker: it runs the turns that
	// frontends send it and starts no triggers, connectors or jobs.
	ChatWorker bool // --chat-worker / LOCALAI_CHAT_WORKER
	// ChatStartTimeout is the budget of a chat start that a frontend sends to a
	// chat worker. Zero means the default (30s, nodes.DefaultChatStartTimeout).
	ChatStartTimeout time.Duration // --chat-start-timeout / LOCALAI_CHAT_START_TIMEOUT
	// ChatWorkerMaxTurns is, on a chat worker, the most turns it runs at once.
	// A start beyond it is refused and its run fails. Zero: no cap.
	ChatWorkerMaxTurns int // --chat-worker-max-turns / LOCALAI_CHAT_WORKER_MAX_TURNS

	// NATS JWT auth (optional; see pkg/natsauth and docs/content/administration/distributed-mode.md)
	NatsAccountSeed  string        // LOCALAI_NATS_ACCOUNT_SEED — account signing seed to mint per-node worker JWTs
	NatsServiceJWT   string        // LOCALAI_NATS_SERVICE_JWT — user JWT for frontends / agent workers
	NatsServiceSeed  string        // LOCALAI_NATS_SERVICE_SEED — signing seed paired with service JWT
	NatsWorkerJWTTTL time.Duration // LOCALAI_NATS_WORKER_JWT_TTL — minted worker JWT lifetime (default 24h)
	NatsRequireAuth  bool          // LOCALAI_NATS_REQUIRE_AUTH — fail startup if NATS credentials are missing
	NatsTLSCA        string        // LOCALAI_NATS_TLS_CA — PEM file for private CA (server verify)
	NatsTLSCert      string        // LOCALAI_NATS_TLS_CERT — client cert for NATS mTLS
	NatsTLSKey       string        // LOCALAI_NATS_TLS_KEY — client key paired with NatsTLSCert

	// S3 configuration (used when StorageURL is set)
	StorageBucket    string // --storage-bucket / LOCALAI_STORAGE_BUCKET
	StorageRegion    string // --storage-region / LOCALAI_STORAGE_REGION
	StorageAccessKey string // --storage-access-key / LOCALAI_STORAGE_ACCESS_KEY
	StorageSecretKey string // --storage-secret-key / LOCALAI_STORAGE_SECRET_KEY
	// StorageAcceptBlobBackend accepts a planned switch of the Files blob
	// backend ("filesystem" or "objectstore"): the database records it in
	// place of the old one. --storage-accept-blob-backend /
	// LOCALAI_STORAGE_ACCEPT_BLOB_BACKEND
	StorageAcceptBlobBackend string
	// PromptCacheStorage is the bucket of the cluster copy of the prompt cache.
	PromptCacheStorage PromptCacheStorage

	// Timeout configuration (all have sensible defaults — zero means use default)
	MCPToolTimeout          time.Duration // MCP tool execution timeout (default 360s)
	MCPDiscoveryTimeout     time.Duration // MCP discovery timeout (default 60s)
	WorkerWaitTimeout       time.Duration // Max wait for healthy worker at startup (default 5m)
	DrainTimeout            time.Duration // Deadline of a node drain before the replicas left on the node are removed (default 10m)
	HealthCheckInterval     time.Duration // Health monitor check interval (default 15s)
	StaleNodeThreshold      time.Duration // Time before a node is considered stale (default 5m)
	NodeHeartbeatCheckpoint time.Duration // Minimum gap between durable heartbeat writes (default 60s, 0 = every beat)
	// ModelConfigResyncInterval is how often a frontend compares its model
	// configs with the shared models directory, to catch a change whose
	// invalidation event it missed (default 30s).
	ModelConfigResyncInterval time.Duration
	// DisablePerModelHealthCheck turns off the health monitor's per-model
	// gRPC probe. When enabled (the default), the monitor pings each model's
	// gRPC address and removes stale node_models rows whose backend has
	// crashed even though the worker's node-level heartbeat is still arriving.
	// Without per-model probing, /embeddings and /completions can be dispatched
	// to a backend that silently returns garbage (see also the cascading
	// model-row cleanup on MarkUnhealthy / MarkDraining).
	DisablePerModelHealthCheck bool

	BackendInstallTimeout time.Duration // NATS round-trip timeout for backend.install (default 15m)
	BackendUpgradeTimeout time.Duration // NATS round-trip timeout for backend.upgrade (default 15m)
	// ModelLoadTimeout is the gRPC deadline for the remote LoadModel call the
	// router issues once a worker has the backend installed and the model files
	// staged. It therefore covers only the backend's own checkpoint load and
	// pipeline init, which for a multi-tens-of-GB diffusion/video checkpoint on
	// unified memory can far exceed the 5m default.
	ModelLoadTimeout time.Duration // gRPC deadline for remote LoadModel (default 5m)
	// ModelLoadWait bounds how long an inference request waits for a model that
	// is being cold-loaded before it is answered with 503 plus live progress. A
	// held HTTP request cannot survive real infrastructure — an ingress or LB
	// idle timeout kills a 20-minute request regardless of what LocalAI does —
	// so the wait is bounded by default.
	//
	// Zero means unset (DefaultModelLoadWait applies); ModelLoadWaitUnbounded
	// records the operator asking for unbounded waiting with
	// LOCALAI_MODEL_LOAD_WAIT=0.
	ModelLoadWait time.Duration
	// ModelLoadStall is how long a running cold load of a model may make no
	// progress before a request starts a load of the same model on another
	// matching node instead of waiting for it. Zero means unset
	// (DefaultModelLoadStall applies); ModelLoadStallNever records
	// LOCALAI_MODEL_LOAD_STALL=0.
	ModelLoadStall time.Duration

	MaxUploadSize int64 // Maximum upload body size in bytes (default 50 GB)

	// DiskHeadroomDisabled turns off the scheduler's free-disk admission check,
	// restoring the pre-#11054 behaviour where node selection ignores whether a
	// node can actually store the model. The check is ON by default because it
	// prevents a measured failure (a node with 0 bytes free accepted a 70GB
	// model and failed 16 minutes into staging); this is the escape hatch for
	// setups where our size estimate is wrong (deduplicating filesystems, a
	// worker that fetches its own weights), not the norm.
	//
	// Disabling does NOT silence the check: it still runs and warns when it
	// would have rejected every node, so the operator keeps the diagnosis
	// without being blocked. See SmartRouter.scheduleNewModel.
	//
	// Stored as the negation of the CLI/runtime flag so the zero value is
	// "enabled" (mirrors PrefixCacheDisabled).
	DiskHeadroomDisabled bool

	// PrefixCacheDisabled turns off prefix-cache-aware routing, falling back to
	// round-robin (the floor). Prefix-cache routing is ON by default in
	// distributed mode; this flag exists so operators can opt out. The CLI
	// surfaces a default-true --distributed-prefix-cache enable flag and sets
	// this when the operator passes --distributed-prefix-cache=false.
	PrefixCacheDisabled bool
	// PrefixCacheTTL is the idle-timeout for prefix-cache index entries and
	// drives the background eviction cadence (eviction runs every TTL/2). Zero
	// means use the prefixcache package default (5m).
	PrefixCacheTTL time.Duration
	// ModelSchedulingJSON is an inline JSON list of per-model scheduling configs
	// applied authoritatively at startup (LOCALAI_MODEL_SCHEDULING).
	ModelSchedulingJSON string
	// ModelSchedulingConfigPath is a path to a YAML file with the same list
	// (LOCALAI_MODEL_SCHEDULING_CONFIG).
	ModelSchedulingConfigPath string
}

// Validate checks that the distributed configuration is internally consistent.
// It returns nil if distributed mode is disabled.
func (c DistributedConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	// No NATS URL is required. The carrier is a setting of the cluster in the
	// database: a new deployment with only PostgreSQL runs on the tunnel, and a
	// deployment with a NATS URL stays on NATS.
	// S3 credentials must be paired
	if (c.StorageAccessKey != "" && c.StorageSecretKey == "") ||
		(c.StorageAccessKey == "" && c.StorageSecretKey != "") {
		return fmt.Errorf("storage-access-key and storage-secret-key must both be set or both empty")
	}
	if err := c.validatePromptCacheStorage(); err != nil {
		return err
	}
	// The registration token guards both the node HTTP register/heartbeat
	// endpoints and the worker file-transfer server (which fails open on an
	// empty token). Enforce it when registration auth is required (the granular
	// flag or the umbrella); otherwise warn.
	if c.RegistrationToken == "" {
		if c.RegistrationAuthRequired() {
			return fmt.Errorf("registration auth is required (LOCALAI_REGISTRATION_REQUIRE_AUTH or LOCALAI_DISTRIBUTED_REQUIRE_AUTH) but LOCALAI_REGISTRATION_TOKEN is empty")
		}
		xlog.Warn("distributed mode running without registration token — node endpoints and the worker file-transfer server are unprotected; set LOCALAI_REGISTRATION_TOKEN, or LOCALAI_DISTRIBUTED_REQUIRE_AUTH=true to fail closed")
	}
	if err := c.NatsAuthConfig().Validate(); err != nil {
		return err
	}
	if err := c.NatsTLSFiles().Validate(); err != nil {
		return err
	}
	// A deployment with no NATS URL runs on the tunnel and has no NATS bus to warn
	// about. The warning comes back when a URL is configured.
	if c.NatsURL != "" {
		c.NatsAuthConfig().WarnIfInsecure(true)
	}
	// Check for negative durations
	for name, d := range map[string]time.Duration{
		FlagMCPToolTimeout:          c.MCPToolTimeout,
		FlagMCPDiscoveryTimeout:     c.MCPDiscoveryTimeout,
		FlagWorkerWaitTimeout:       c.WorkerWaitTimeout,
		FlagDrainTimeout:            c.DrainTimeout,
		FlagHealthCheckInterval:     c.HealthCheckInterval,
		FlagStaleNodeThreshold:      c.StaleNodeThreshold,
		FlagNodeHeartbeatCheckpoint: c.NodeHeartbeatCheckpoint,
		FlagBackendInstallTimeout:   c.BackendInstallTimeout,
		FlagBackendUpgradeTimeout:   c.BackendUpgradeTimeout,
		FlagModelLoadTimeout:        c.ModelLoadTimeout,
		FlagChatStartTimeout:        c.ChatStartTimeout,
	} {
		if d < 0 {
			return fmt.Errorf("%s must not be negative", name)
		}
	}
	if c.ChatWorkerMaxTurns < 0 {
		return fmt.Errorf("%s must not be negative", FlagChatWorkerMaxTurns)
	}
	if c.ModelConfigResyncInterval < 0 {
		return fmt.Errorf("%s must not be negative", FlagModelConfigResyncInterval)
	}
	return nil
}

// PromptCacheStorage is an S3 bucket for the cluster copy of the prompt cache.
// Without a bucket, the copy uses the store of the file staging.
//
// The workers hold the credentials of the file staging, and with them a worker
// can read and delete the copies of every user. Only a bucket that those
// credentials do not open keeps the copies apart, so the credentials here are
// for the frontends only.
type PromptCacheStorage struct {
	Bucket string // --prompt-cache-storage-bucket / LOCALAI_PROMPT_CACHE_STORAGE_BUCKET
	// The others are the ones of the file staging when they are empty.
	URL       string // --prompt-cache-storage-url / LOCALAI_PROMPT_CACHE_STORAGE_URL
	Region    string // --prompt-cache-storage-region / LOCALAI_PROMPT_CACHE_STORAGE_REGION
	AccessKey string // --prompt-cache-storage-access-key / LOCALAI_PROMPT_CACHE_STORAGE_ACCESS_KEY
	SecretKey string // --prompt-cache-storage-secret-key / LOCALAI_PROMPT_CACHE_STORAGE_SECRET_KEY
}

func (c DistributedConfig) validatePromptCacheStorage() error {
	s := c.PromptCacheStorage
	if s.Bucket == "" {
		if s != (PromptCacheStorage{}) {
			return fmt.Errorf("prompt-cache-storage-bucket must be set when another prompt-cache-storage option is")
		}
		return nil
	}
	if (s.AccessKey == "") != (s.SecretKey == "") {
		return fmt.Errorf("prompt-cache-storage-access-key and prompt-cache-storage-secret-key must both be set or both empty")
	}
	if s.URL == "" && c.StorageURL == "" {
		return fmt.Errorf("prompt-cache-storage-bucket needs prompt-cache-storage-url or storage-url")
	}
	return nil
}

// PromptCacheBucket is the S3 bucket of the cluster copy, with what the file
// staging gives. ok is false when the copy uses the store of the file staging.
func (c DistributedConfig) PromptCacheBucket() (s PromptCacheStorage, ok bool) {
	s = c.PromptCacheStorage
	if s.Bucket == "" {
		return s, false
	}
	s.URL, s.Region = cmp.Or(s.URL, c.StorageURL), cmp.Or(s.Region, c.StorageRegion)
	if s.AccessKey == "" {
		s.AccessKey, s.SecretKey = c.StorageAccessKey, c.StorageSecretKey
	}
	return s, true
}

// PromptCacheOpenToWorkers reports whether the credentials that the workers
// have for the file staging open the bucket of the cluster copy too. LocalAI
// cannot see the rights of another key, so false is no proof.
func (c DistributedConfig) PromptCacheOpenToWorkers() bool {
	s, ok := c.PromptCacheBucket()
	return c.StorageURL != "" &&
		(!ok || s.AccessKey == c.StorageAccessKey || (s.URL == c.StorageURL && s.Bucket == c.StorageBucket))
}

// WorkersShareNATS reports whether a worker can read the messages that the
// NATS server at natsURL carries to other workers: only a credential for each
// worker limits it to its own subjects. LocalAI cannot see whether the server
// also takes clients without one, so false is no proof.
func (c DistributedConfig) WorkersShareNATS(natsURL string) bool {
	return natsURL != "" && !c.NatsAuthConfig().CanMintWorkers()
}

// Distributed config options

var EnableDistributed = func(o *ApplicationConfig) {
	o.Distributed.Enabled = true
}

func WithDistributedInstanceID(id string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.InstanceID = id
	}
}

// WithDistributedPeerAddress sets the address at which other frontends dial this
// one.
func WithDistributedPeerAddress(addr string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.PeerAddress = addr
	}
}

// WithDistributedPeerTLS makes this frontend dial its peers over wss, trusting
// the CA in caFile, or the system roots when caFile is empty.
func WithDistributedPeerTLS(caFile string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.PeerTLS = true
		o.Distributed.PeerTLSCA = caFile
	}
}

func WithNatsURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsURL = url
	}
}

// WorkerAuthToken is the bearer token between the frontends and the workers for
// the data plane. It is derived from the registration token, and empty when
// there is none.
func (c DistributedConfig) WorkerAuthToken() string {
	return workerctl.WorkerAuthToken(c.RegistrationToken)
}

func WithRegistrationToken(token string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.RegistrationToken = token
	}
}

func WithNatsAccountSeed(seed string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsAccountSeed = seed
	}
}

func WithNatsServiceJWT(jwt string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsServiceJWT = jwt
	}
}

func WithNatsServiceSeed(seed string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsServiceSeed = seed
	}
}

func WithNatsWorkerJWTTTL(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsWorkerJWTTTL = d
	}
}

var EnableNatsRequireAuth = func(o *ApplicationConfig) {
	o.Distributed.NatsRequireAuth = true
}

// EnableRegistrationRequireAuth makes an empty registration token a hard error
// in distributed mode (see DistributedConfig.RegistrationRequireAuth).
var EnableRegistrationRequireAuth = func(o *ApplicationConfig) {
	o.Distributed.RegistrationRequireAuth = true
}

// EnableDistributedRequireAuth is the umbrella switch implying both
// NatsRequireAuth and RegistrationRequireAuth (see DistributedConfig.RequireAuth).
var EnableDistributedRequireAuth = func(o *ApplicationConfig) {
	o.Distributed.RequireAuth = true
}

// WorkerRegistrationNeedsSecret reports whether a worker must prove who it is
// to register: with a join token, the registration token or its own
// credential. It is true whenever authentication is off. No account protects
// such a frontend, so a registration with no proof would let anyone who
// reaches the port join as a worker.
//
// A frontend with authentication keeps what it always did: it is open when
// it has no registration token, and says so in its log.
func (o *ApplicationConfig) WorkerRegistrationNeedsSecret() bool {
	return !o.Auth.Enabled
}

// RegistrationAuthRequired reports whether an empty registration token must be
// treated as a fatal misconfiguration — the granular flag or the umbrella.
func (c DistributedConfig) RegistrationAuthRequired() bool {
	return c.RegistrationRequireAuth || c.RequireAuth
}

// NatsAuthRequired reports whether NATS JWT credentials must be present — the
// granular flag or the umbrella.
func (c DistributedConfig) NatsAuthRequired() bool {
	return c.NatsRequireAuth || c.RequireAuth
}

func WithNatsTLSCA(path string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsTLSCA = path
	}
}

func WithNatsTLSCert(path string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsTLSCert = path
	}
}

func WithNatsTLSKey(path string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NatsTLSKey = path
	}
}

func WithStorageURL(url string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageURL = url
	}
}

// WithStorageAcceptBlobBackend accepts a planned switch of the Files blob
// backend to backend ("filesystem" or "objectstore").
func WithStorageAcceptBlobBackend(backend string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageAcceptBlobBackend = backend
	}
}

func WithStorageBucket(bucket string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageBucket = bucket
	}
}

func WithStorageRegion(region string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageRegion = region
	}
}

func WithStorageAccessKey(key string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageAccessKey = key
	}
}

func WithStorageSecretKey(key string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StorageSecretKey = key
	}
}

// WithPromptCacheStorage sets the bucket of the cluster copy of the prompt
// cache.
func WithPromptCacheStorage(s PromptCacheStorage) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.PromptCacheStorage = s
	}
}

func WithBackendInstallTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.BackendInstallTimeout = d
	}
}

func WithBackendUpgradeTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.BackendUpgradeTimeout = d
	}
}

func WithModelLoadTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ModelLoadTimeout = d
	}
}

// WithModelLoadWait sets how long a request waits for a cold-loading model. A
// zero d records the operator asking for unbounded waiting: "set the knob to
// zero" cannot sensibly mean "use the default".
func WithModelLoadWait(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		if d == 0 {
			d = ModelLoadWaitUnbounded
		}
		o.Distributed.ModelLoadWait = d
	}
}

// WithModelLoadStall sets how long a running load may make no progress before
// a request starts another load of the model on another node. A zero d means
// never.
func WithModelLoadStall(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		if d == 0 {
			d = ModelLoadStallNever
		}
		o.Distributed.ModelLoadStall = d
	}
}

// WithModelConfigResyncInterval sets how often a frontend resyncs its model
// configs from the shared models directory. Zero means the default.
func WithModelConfigResyncInterval(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ModelConfigResyncInterval = d
	}
}

// WithStaleNodeThreshold sets how long a node may go without a durable
// heartbeat before the health monitor marks it offline. It has to be raised
// alongside WithNodeHeartbeatCheckpoint: a checkpoint interval wider than this
// threshold makes every healthy node look dead the moment its beats start
// being suppressed.
func WithStaleNodeThreshold(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.StaleNodeThreshold = d
	}
}

// WithDrainTimeout sets the default deadline of a node drain.
func WithDrainTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.DrainTimeout = d
	}
}

// WithNodeHeartbeatCheckpoint bounds durable heartbeat writes. A zero d is
// deliberately not special-cased into "unbounded": NodeHeartbeatCheckpointOrDefault
// reads zero as unset, and an operator who wants a write per beat sets a value
// below the worker's heartbeat interval instead.
func WithNodeHeartbeatCheckpoint(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.NodeHeartbeatCheckpoint = d
	}
}

var EnableAutoApproveNodes = func(o *ApplicationConfig) {
	o.Distributed.AutoApproveNodes = true
}

// EnableDistributedSharedModels marks the cluster as sharing one models
// directory across all nodes, so the router skips staging model files to
// workers (see DistributedConfig.SharedModels).
var EnableDistributedSharedModels = func(o *ApplicationConfig) {
	o.Distributed.SharedModels = true
}

// EnableDistributedChatWorkers sends unattended chat turns to chat workers
// (see DistributedConfig.ChatWorkers).
var EnableDistributedChatWorkers = func(o *ApplicationConfig) {
	o.Distributed.ChatWorkers = true
}

// WithChatStartTimeout sets the budget of a chat start sent to a chat worker
// (see DistributedConfig.ChatStartTimeout). Zero keeps the default.
func WithChatStartTimeout(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ChatStartTimeout = d
	}
}

// DefaultChatWorkerMaxTurns is the default of --chat-worker-max-turns.
const DefaultChatWorkerMaxTurns = 32

// WithChatWorkerMaxTurns sets the most turns a chat worker runs at once (see
// DistributedConfig.ChatWorkerMaxTurns). Zero means no cap.
func WithChatWorkerMaxTurns(n int) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ChatWorkerMaxTurns = n
	}
}

// EnableChatWorker makes this instance a chat worker (see
// DistributedConfig.ChatWorker).
var EnableChatWorker = func(o *ApplicationConfig) {
	o.Distributed.ChatWorker = true
}

// DisableDiskHeadroomCheck turns off the scheduler's free-disk admission
// check (see DistributedConfig.DiskHeadroomDisabled). The check is enabled by
// default in distributed mode.
var DisableDiskHeadroomCheck = func(o *ApplicationConfig) {
	o.Distributed.DiskHeadroomDisabled = true
}

// DisablePrefixCache turns off prefix-cache-aware routing (falls back to
// round-robin). Prefix-cache routing is enabled by default in distributed mode.
var DisablePrefixCache = func(o *ApplicationConfig) {
	o.Distributed.PrefixCacheDisabled = true
}

// WithPrefixCacheTTL sets the prefix-cache index idle-timeout (and the
// background eviction cadence, which runs every TTL/2).
func WithPrefixCacheTTL(d time.Duration) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.PrefixCacheTTL = d
	}
}

// WithModelSchedulingJSON sets the inline-JSON declarative scheduling config.
func WithModelSchedulingJSON(s string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ModelSchedulingJSON = s
	}
}

// WithModelSchedulingConfigPath sets the path to a YAML declarative scheduling
// config file.
func WithModelSchedulingConfigPath(path string) AppOption {
	return func(o *ApplicationConfig) {
		o.Distributed.ModelSchedulingConfigPath = path
	}
}

// Flag names for distributed timeout / interval configuration. These are
// the kebab-case identifiers kong derives from the matching RunCMD struct
// fields; they appear in Validate error messages and any other operator-
// facing surface that needs to reference a specific knob by name. Keeping
// them as constants prevents the string from drifting from the actual
// flag a future rename would produce.
const (
	FlagMCPToolTimeout          = "mcp-tool-timeout"
	FlagMCPDiscoveryTimeout     = "mcp-discovery-timeout"
	FlagWorkerWaitTimeout       = "worker-wait-timeout"
	FlagDrainTimeout            = "drain-timeout"
	FlagHealthCheckInterval     = "health-check-interval"
	FlagStaleNodeThreshold      = "stale-node-threshold"
	FlagNodeHeartbeatCheckpoint = "node-heartbeat-checkpoint"
	FlagBackendInstallTimeout   = "backend-install-timeout"
	FlagBackendUpgradeTimeout   = "backend-upgrade-timeout"
	FlagModelLoadTimeout        = "model-load-timeout"
	FlagModelLoadWait           = "model-load-wait"
	FlagChatStartTimeout        = "chat-start-timeout"
	FlagChatWorkerMaxTurns      = "chat-worker-max-turns"
	// FlagDiskHeadroomCheck names the disk-headroom toggle. It is quoted in
	// the warning the check emits while disabled, so the operator reading a
	// log line knows exactly which knob produced it.
	FlagDiskHeadroomCheck = "distributed-disk-headroom-check"
)

// FlagModelConfigResyncInterval names the model config resync interval.
const FlagModelConfigResyncInterval = "model-config-resync-interval"

// DefaultModelConfigResyncInterval bounds how long a frontend that missed a
// models invalidation serves an old model config. It matches the tick of the
// replica reconciler, which acts on those configs.
const DefaultModelConfigResyncInterval = 30 * time.Second

// Defaults for distributed timeouts.
const (
	DefaultMCPToolTimeout      = 360 * time.Second
	DefaultMCPDiscoveryTimeout = 60 * time.Second
	DefaultWorkerWaitTimeout   = 5 * time.Minute
	// DefaultDrainTimeout is the deadline of a node drain. It matches
	// nodes.DefaultDrainTimeout.
	DefaultDrainTimeout        = 10 * time.Minute
	DefaultHealthCheckInterval = 15 * time.Second
	// A beat that only refreshes the timestamp is now dropped until the
	// checkpoint interval elapses, so the persisted column is up to one
	// interval stale by design. The threshold covers that plus jitter.
	// A genuinely dead node is still caught sooner by the per-model gRPC
	// health check and by request-time failure, neither of which reads this.
	DefaultStaleNodeThreshold      = 5 * time.Minute
	DefaultNodeHeartbeatCheckpoint = 60 * time.Second
	DefaultBackendInstallTimeout   = 15 * time.Minute
	DefaultBackendUpgradeTimeout   = 15 * time.Minute
	DefaultModelLoadTimeout        = 5 * time.Minute
	// DefaultModelLoadWait is how long a request waits for a cold-loading model
	// before it is answered with 503 and live progress. Chosen to sit under the
	// idle timeout of typical ingress/LB defaults, so the answer comes from
	// LocalAI (with progress the client can act on) rather than from a proxy
	// dropping the connection.
	DefaultModelLoadWait = 60 * time.Second
	// DefaultModelLoadStall is how long a running load may sit without
	// progress before requests start a load on another node. A checkpoint
	// load reports no progress while the backend reads its weights, so this
	// is well above the time of a healthy phase change.
	DefaultModelLoadStall = 5 * time.Minute
)

// ModelLoadStallNever records LOCALAI_MODEL_LOAD_STALL=0: requests never start
// a second load because the first one stalls.
const ModelLoadStallNever = -1 * time.Second

// ModelLoadWaitUnbounded records LOCALAI_MODEL_LOAD_WAIT=0 — "wait as long as
// it takes" — which a plain zero cannot express, since zero also means "unset,
// use the default". Only deployments with no proxy in front should use it.
const ModelLoadWaitUnbounded = -1 * time.Second

// DefaultMaxUploadSize is the default maximum upload body size (50 GB).
const DefaultMaxUploadSize int64 = 50 << 30

// NatsTLSFiles returns NATS TLS/mTLS PEM paths for the messaging client.
func (c DistributedConfig) NatsTLSFiles() messaging.TLSFiles {
	return messaging.TLSFiles{
		CA:   c.NatsTLSCA,
		Cert: c.NatsTLSCert,
		Key:  c.NatsTLSKey,
	}
}

// NatsMessagingOptions builds messaging client options (JWT + TLS) for distributed components.
// Pass explicit userJWT/userSeed when set (e.g. worker overrides); empty uses service JWT from config.
func (c DistributedConfig) NatsMessagingOptions(userJWT, userSeed string) []messaging.Option {
	var opts []messaging.Option
	jwt, seed := userJWT, userSeed
	if jwt == "" && seed == "" {
		auth := c.NatsAuthConfig()
		jwt, seed = auth.ServiceUserJWT, auth.ServiceUserSeed
	}
	if jwt != "" && seed != "" {
		opts = append(opts, messaging.WithUserJWT(jwt, seed))
	}
	if tls := c.NatsTLSFiles(); tls.Enabled() {
		opts = append(opts, messaging.WithTLS(tls))
	}
	return opts
}

// NatsAuthConfig builds pkg/natsauth settings from distributed configuration.
func (c DistributedConfig) NatsAuthConfig() natsauth.Config {
	return natsauth.Config{
		AccountSeed:     c.NatsAccountSeed,
		ServiceUserJWT:  c.NatsServiceJWT,
		ServiceUserSeed: c.NatsServiceSeed,
		WorkerJWTTTL:    c.NatsWorkerJWTTTL,
		RequireAuth:     c.NatsAuthRequired(),
	}
}

// BackendInstallTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) BackendInstallTimeoutOrDefault() time.Duration {
	return cmp.Or(c.BackendInstallTimeout, DefaultBackendInstallTimeout)
}

// BackendUpgradeTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) BackendUpgradeTimeoutOrDefault() time.Duration {
	return cmp.Or(c.BackendUpgradeTimeout, DefaultBackendUpgradeTimeout)
}

// ModelLoadTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) ModelLoadTimeoutOrDefault() time.Duration {
	return cmp.Or(c.ModelLoadTimeout, DefaultModelLoadTimeout)
}

// MCPToolTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) MCPToolTimeoutOrDefault() time.Duration {
	return cmp.Or(c.MCPToolTimeout, DefaultMCPToolTimeout)
}

// MCPDiscoveryTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) MCPDiscoveryTimeoutOrDefault() time.Duration {
	return cmp.Or(c.MCPDiscoveryTimeout, DefaultMCPDiscoveryTimeout)
}

// WorkerWaitTimeoutOrDefault returns the configured timeout or the default.
func (c DistributedConfig) WorkerWaitTimeoutOrDefault() time.Duration {
	return cmp.Or(c.WorkerWaitTimeout, DefaultWorkerWaitTimeout)
}

// DrainTimeoutOrDefault returns the configured drain deadline or the default.
func (c DistributedConfig) DrainTimeoutOrDefault() time.Duration {
	return cmp.Or(c.DrainTimeout, DefaultDrainTimeout)
}

// HealthCheckIntervalOrDefault returns the configured interval or the default.
func (c DistributedConfig) HealthCheckIntervalOrDefault() time.Duration {
	return cmp.Or(c.HealthCheckInterval, DefaultHealthCheckInterval)
}

// ModelConfigResyncIntervalOrDefault returns the configured interval or the
// default.
func (c DistributedConfig) ModelConfigResyncIntervalOrDefault() time.Duration {
	return cmp.Or(c.ModelConfigResyncInterval, DefaultModelConfigResyncInterval)
}

// StaleNodeThresholdOrDefault returns the configured threshold or the default.
func (c DistributedConfig) StaleNodeThresholdOrDefault() time.Duration {
	return cmp.Or(c.StaleNodeThreshold, DefaultStaleNodeThreshold)
}

// NodeHeartbeatCheckpointOrDefault returns the configured interval or the
// default. A configured zero is indistinguishable from unset here, which is
// intentional: cmp.Or falls back to the default, and an operator who wants a
// write per beat sets a value below the heartbeat interval instead.
func (c DistributedConfig) NodeHeartbeatCheckpointOrDefault() time.Duration {
	return cmp.Or(c.NodeHeartbeatCheckpoint, DefaultNodeHeartbeatCheckpoint)
}

// MaxUploadSizeOrDefault returns the configured max upload size or the default.
func (c DistributedConfig) MaxUploadSizeOrDefault() int64 {
	return cmp.Or(c.MaxUploadSize, DefaultMaxUploadSize)
}
