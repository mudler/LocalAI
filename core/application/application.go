package application

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	corebackend "github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/changeorigin"
	addonendpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/backendlib"
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/pins"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	"github.com/mudler/LocalAI/core/services/addons/updates"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/core/services/addons/userlimit"
	"github.com/mudler/LocalAI/core/services/addons/usersettings"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/backendupdates"
	"github.com/mudler/LocalAI/core/services/cloudproxy/mitm"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/collections"
	"github.com/mudler/LocalAI/core/services/facerecognition"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/failover/distsync"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/instancejoin"
	"github.com/mudler/LocalAI/core/services/loadoutcome"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	localaiInproc "github.com/mudler/LocalAI/core/services/localaitools/inproc"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/core/services/modelusage"
	"github.com/mudler/LocalAI/core/services/monitoring"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/plugins"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pccluster "github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/remotes"
	"github.com/mudler/LocalAI/core/services/routing/admission"
	"github.com/mudler/LocalAI/core/services/routing/billing"
	"github.com/mudler/LocalAI/core/services/routing/corpus"
	"github.com/mudler/LocalAI/core/services/routing/pii"
	"github.com/mudler/LocalAI/core/services/routing/piidetector"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/convert"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostexec"
	"github.com/mudler/LocalAI/core/services/studio/jobs"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/sharedfolders"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/textindex"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/LocalAI/core/services/voiceprofile"
	"github.com/mudler/LocalAI/core/services/voicerecognition"
	"github.com/mudler/LocalAI/core/telemetry"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/core/trace"
	"github.com/mudler/LocalAI/core/trace/tracepersist"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	pkggrpc "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/modelsearch"
	"github.com/mudler/LocalAI/pkg/signals"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// faceEmbeddingDim is the expected dimension for face embeddings.
// Set to 0 so the Registry accepts whatever dim the loaded recognizer
// produces — ArcFace R50 is 512-d, MBF is 512-d, SFace is 128-d, and
// the insightface backend can load any of them via LoadModel options.
// Locking this to a specific value would force a single recognizer
// family per deployment; we keep the door open instead.
const faceEmbeddingDim = 0

// voiceEmbeddingDim is the expected dimension for speaker embeddings.
// 0 so the Registry accepts whatever dim the loaded recognizer
// produces — ECAPA-TDNN is 192, WeSpeaker ResNet34 is 256, 3D-Speaker
// ERes2Net is 192, CAM++ is 512.
const voiceEmbeddingDim = 0

type Application struct {
	// studioMCPDiscovery reuses, for a short time, what agent workers said
	// about the MCP servers of a model (see studioMCP). Per instance.
	studioMCPDiscovery mcpTools.DiscoveryCache
	// modelUsage records when each model was last used (core/services/modelusage).
	modelUsage *modelusage.FileTracker
	// reclaimer deletes the least recently used items of a storage category
	// when it passes a limit (core/services/reclaim). Collectors register
	// with it at startup; it stays idle for a category that is not enabled.
	reclaimer *reclaim.Enforcer
	// promptCache is the disk tier of the prompt cache of this node and
	// promptCacheNodes the seam purges and usage go through (see
	// prompt_cache.go). Guarded by promptCacheMu.
	promptCacheMu    sync.RWMutex
	promptCache      *promptcachesvc.Node
	promptCacheNodes promptcachesvc.Nodes
	// promptCacheDist is the worker sync of distributed mode, nil otherwise.
	promptCacheDist *promptcachesvc.Distributed
	// promptCacheStore and promptCacheRunner are the cluster copy (see
	// prompt_cache_cluster.go), nil outside distributed mode.
	promptCacheStore  *pccluster.Service
	promptCacheRunner *pccluster.Runner

	// shareKinds are the services whose resource kinds are shared through
	// the policy; shareKindsPolicy is the policy they were registered with
	// once the owner opened it. See RegisterShareKinds.
	shareKindsMu     sync.Mutex
	shareKinds       []policy.KindProvider
	shareKindsPolicy *policy.Policy
	// hostKindsOnce registers the host's own kinds (connection, collection).
	hostKindsOnce sync.Once

	addonPolicy         *policy.Policy
	addonStore          *policy.Store
	addonResourceExists func(context.Context, policy.ResourceKey) (bool, error)
	// addonReconcileTick drives the pending-registration retry; nil is a real
	// 30 second ticker. addonReconcile is that loop once the owner started it.
	addonReconcileTick     <-chan time.Time
	addonReconcile         *policy.ReconcileLoop
	addonHostSettings      *hostsettings.Store
	addonHostSettingsClose func()
	addonHostSettingsDone  <-chan struct{}
	// addonHostSettingsOnClose observes closure while owner storage is still guarded.
	addonHostSettingsOnClose func()
	addonGateway             *gateway.Gateway
	addonServer              *http.Server
	addonSources             *catalog.Sources
	// addonAdminCheck is the owner's administrator check, the one the manager gets.
	addonAdminCheck func(context.Context, contract.Actor) error
	librarySnap     librarySnapshot
	backendLibrary  *backendlib.Installer
	// libraryJobs runs every library install of this node under one guard;
	// see LibraryJobs.
	libraryJobsMu  sync.Mutex
	libraryJobs    *backendlib.JobRunner
	libraryJobsFor *backendlib.Installer
	// addonCredentials is nil in a process that keeps no managed credentials.
	addonCredentials *managedcreds.Manager
	// addonBranding is nil where add-ons cannot brand.
	addonBranding *brandlayer.Manager
	// addonSetup is nil where no add-on can hold the setup page.
	addonSetup *setupstate.Manager
	// addonUserLimit is nil where no add-on can limit the accounts.
	addonUserLimit     *userlimit.Manager
	addonManager       *addons.Manager
	addonHostOps       *addonruntime.HostOps
	addonNotifications atomic.Pointer[hostops.DelegatedHost]
	// installedAddons lists the installed add-ons for the revocation of a
	// user's access; nil reads the manager (see listInstalledAddons).
	installedAddons func(context.Context) ([]string, error)
	// bindingsOff switches off a user's connector bindings of an add-on;
	// nil uses the connector service (see switchOffBindings).
	bindingsOff func(ctx context.Context, userID, addonID string) error
	// addonDeliveries bounds the deliveries of events to each subscriber.
	addonDeliveries deliveryLimiter
	// addonDeliveryRuns are the deliveries that run.
	addonDeliveryRuns deliveryRuns
	// hostAuthority answers what each add-on may call; see addonAuthority.
	hostAuthority      hostops.Authority
	addonAuthorityOnce sync.Once
	addonGrantStore    addons.GrantStore
	// addonGrants is the owner's host grants document and its glue; nil elsewhere.
	addonGrants *addonHostGrants
	// addonTransfers holds the handles of connector file transfers; see transfers.
	addonTransfers     *hostops.Transfers
	addonTransfersOnce sync.Once
	addonDataRoot      string // parent of the private data directory of each add-on; empty when none runs here
	addonsProbe        addonsProbeState
	modelsProbe        modelsProbeState

	// addonHostDataDir gives the data directory of an add-on that is not
	// under addonDataRoot (an add-on in WSL 2); nil or "" means the default.
	addonHostDataDir func(id string) string

	// libraryStore is the library sources file when no add-on owner runs here.
	libraryStore   *catalog.Sources
	libraryStoreMu sync.Mutex

	// The per-person add-on settings are built once: the routes and the chats
	// read the same store.
	addonUserSettingsOnce sync.Once
	modelSearchOnce       sync.Once
	modelSearchHost       *modelsearch.Host
	addonUserSettings     usersettings.Store
	addonUserSettingsErr  error

	// The delegations of add-ons are built once: the routes, the host
	// operations and the connector manager share the store.
	addonDelegationsOnce sync.Once
	addonDelegations     delegations.Store
	addonDelegationsErr  error
	// The add-on reminders: the records, shared like the delegations, and
	// the runner of the add-on owner. addonResources reads resource names;
	// addonReminderAddons replaces the add-on manager in tests.
	addonReminderOnce   sync.Once
	addonReminders      reminders.Store
	addonReminderErr    error
	addonReminderMu     sync.Mutex
	addonReminderRunner *reminders.Runner
	addonReminderStop   func()
	addonReminderAddons reminderAddons
	addonResources      reminderNames

	// The pin store is built once so the routes and the retention sweep share it.
	addonPinStoreOnce    sync.Once
	addonPinStore        pins.Store
	addonPinStoreErr     error
	webSocketTicketsOnce sync.Once
	webSocketTickets     *auth.WebSocketTickets
	backendLoader        *config.ModelConfigLoader
	modelLoader          *model.ModelLoader
	applicationConfig    *config.ApplicationConfig
	startupConfig        *config.ApplicationConfig // Stores original config from env vars (before file loading)
	templatesEvaluator   *templates.Evaluator
	galleryService       *galleryop.GalleryService
	// addonRecommend is the source of models.recommend, set by the HTTP setup.
	addonRecommend atomic.Pointer[func(context.Context) (hostops.ModelRecommendations, error)]

	collectionsService atomic.Pointer[collections.Service]
	faceRegistry       facerecognition.Registry
	voiceRegistry      voicerecognition.Registry
	voiceProfileStore  *voiceprofile.Store
	studioStore        store.Store  // the studio loop's chats; see initStudioStore
	studioStoreKind    string       // "gorm", "json" or "memory"
	studioAgents       agents.Store // saved agents; same kind as the chats store
	// notifier is the notification center. It starts with the application
	// and does not depend on the chats; see initNotifications.
	notifier *notify.Service
	// loadOutcomes knows how the last load of each model ended.
	loadOutcomes *loadoutcome.Service
	// studioWeb serves the built-in web tools of the chats.
	studioWeb *studioWeb
	// studioSelf lists the addresses of this server that a model's request
	// never reaches: web_fetch refuses them, and the Sandbox proxy gets them
	// with each allow of egress.check. One list, built once; see serverSelf.
	studioSelfOnce sync.Once
	studioSelf     func() []netip.Prefix
	// The list settings of the Sandbox network, each with its last valid
	// value; see studioEgressSettings.
	studioEgressListsOnce sync.Once
	studioAuditOnce       sync.Once
	studioAudit           hostexec.AuditStore // the audit of the commands, see studioHostExecAudit
	studioEgressPorts     *lastGood[[]int]
	studioEgressExtra     *lastGood[[]string]
	studioEgressAllowed   *lastGood[[]egress.AllowedHost]
	studioMarks           convert.Marks // what the conversion of the old data did
	studioConvertMu       sync.Mutex    // one conversion at a time in this process
	studioTriggers        *studio.Triggers
	studioTriggerStore    triggers.Store
	studioJobStore        jobs.Store
	studioJobs            *studio.Jobs
	studioJobsStop        context.CancelFunc
	studioTriggersStop    context.CancelFunc
	studioWorkflowStore   wfstore.Store
	studioWorkflows       *studio.Workflows
	studioWorkflowsStop   context.CancelFunc
	studioLoopStore       loops.Store
	studioLoops           *studio.Loops
	studioLoopsStop       context.CancelFunc
	studioHandoverStore   handover.Store
	studioHandovers       *studio.Handovers
	studioHandoversStop   context.CancelFunc // nil on a process that does not drive the jobs
	cloudAuth             *modelauth.Service
	studioConnStore       connectors.Store
	studioMCPStore        mcpconns.Store
	studioProjectStore    projects.Store
	studioMCPConns        *mcpconns.Service
	studioConnectors      *studio.Connectors
	studioConnectorsHook  atomic.Pointer[studio.Connectors] // the same manager, for the inbox hook that runs on other goroutines
	notifyPusher          *notify.Pusher                    // browser push of the notifier; nil when there is nowhere to keep subscriptions
	studioLocks           []*advisorylock.HeldLock          // leader locks of the chat hosts, closed by Shutdown
	studioConnectorsStop  context.CancelFunc
	bindingCapsStop       context.CancelFunc // stops the one-time permissions migration of the connector bindings
	bindingCapsDone       chan struct{}      // closed when that migration returned
	pluginsStop           context.CancelFunc // stops the refresh loop of the Plugins service
	pluginsDone           chan struct{}      // closed when that loop returned
	studioProvider        *provider.Provider
	studioService         *studio.Service
	studioWorkerSub       messaging.Subscription // the chat start subscription of a chat worker; nil otherwise
	addonHostOpSub        messaging.Subscription // takes the host operations that the add-on owner forwards; nil otherwise
	addonStarts           startMemo              // the agent runs that forwarded starts made, by request
	addonStartLocks       sync.Map               // delegation ID -> *sync.Mutex, for the count of runs at once
	studioWorkerNode      *chatWorkerNode        // the chat worker's row in the node list; nil otherwise
	studioTempDir         string                 // removed at shutdown; set only in memory-only mode
	studioHostExec        *hostexec.Runner       // the chats' built-in bash on this machine
	studioFiles           *files.Service
	pluginsService        atomic.Pointer[plugins.Service] // set at startup after the chats service; turns read it
	pluginsReason         string
	studioFilesIndex      io.Closer          // closes the workspace index: ends pending blob removals, frees the JSON folder
	studioFilesTemp       string             // blob cache folder of a cluster with no data path; removed at shutdown
	studioTextIndex       *textindex.Indexer // the text of the documents in the files; nil when files are off
	studioTextIndexStop   func()             // stops the indexer's loop and waits for it; nil when it does not run
	authDB                *gorm.DB
	metricsService        *monitoring.LocalAIMetricsService
	telemetryService      *telemetry.Service
	statsRecorder         *billing.Recorder
	fallbackUser          *auth.User
	piiRedactor           *pii.Redactor
	piiEvents             pii.EventStore
	mitmCA                atomic.Pointer[mitm.CA]
	mitmServer            atomic.Pointer[mitm.Server]
	mitmMutex             sync.Mutex // serializes Stop+Start; readers use atomic loads
	// mitmHostConflicts records duplicate-host claims across model configs.
	// Non-empty disables the MITM listener until resolved — the strict
	// 1-to-1 host↔model invariant the dispatcher relies on. Read by
	// /api/middleware/status so the admin UI can surface the cause.
	mitmHostConflicts atomic.Pointer[map[string][]string]
	routerDecisions   router.DecisionStore
	routerRegistry    *router.Registry
	routerCorpus      *corpus.Manager
	admissionLimiter  *admission.Limiter
	failoverManager   *failover.Manager
	remotes           remotes.Service
	federation        remotes.Federation
	watchdogMutex     sync.Mutex
	watchdogStop      chan bool

	// p2pNet is the P2P layer (p2pnet); see p2pnet.go.
	p2pNetOnce sync.Once
	p2pNet     *p2pNet

	// remotesStop cancels the startup refresh of the remotes and waits for it.
	remotesStop func()

	// Distributed mode services (nil when not in distributed mode)
	distributed *DistributedServices

	// workers is the worker pool of a single-machine instance
	// (--accept-workers), nil while it is not built: without the option, or
	// in auto mode before the first call that needs it. It is never set
	// together with distributed. The lazy build is in worker_pool_lazy.go.
	workers      atomic.Pointer[WorkerPool]
	workersMu    sync.Mutex
	workersErr   error
	workersClose bool

	// instanceJoin is the join of this instance to another one as a worker
	// (instance_join.go); nil when this instance cannot join.
	instanceJoin     *instancejoin.Manager
	instanceIdentity string

	// failoverSync shares failover state between frontends; nil in
	// standalone mode or when it could not start.
	failoverSync *distsync.Sync
	// failoverLock is the probe-leader lock this frontend holds or tries
	// for; nil when failoverSync is nil.
	failoverLock *advisorylock.HeldLock

	// clusterSettings holds the memory and runtime settings every frontend
	// shares in distributed mode; nil in standalone mode.
	clusterSettings atomic.Pointer[clustersettings.Service]
	// clusterRuntimeApplied is the cluster runtime document this frontend
	// last put into effect, so a new revision applies only what changed.
	// Guarded by the service's apply serialisation.
	clusterRuntimeApplied config.RuntimeSettings
	// startupClusterEnv are the cluster-wide settings that env or flags set
	// on this frontend, and startupClusterValues the values of all of them
	// before runtime_settings.json: a key the cluster document does not
	// hold takes that value, not the file's.
	// clusterRuntimeReady is set once this frontend has seeded the cluster
	// runtime document; until then a document is not applied or cached, so
	// a failed seed leaves the frontend on its own settings and the next
	// attempt offers them again. clusterRuntimeMu orders the applies.
	clusterRuntimeReady atomic.Bool
	clusterRuntimeMu    sync.Mutex
	// clusterStartHook runs in tests at a stage of StartClusterSettings
	// ("memory", "runtime"), just before the stored document is applied, to
	// deliver a newer document at that moment.
	clusterStartHook func(stage string)
	// seedRuntime replaces the seed of the cluster runtime document in
	// tests; nil seeds the store.
	seedRuntime          func(ctx context.Context, svc *clustersettings.Service, env, file config.RuntimeSettings) (bool, error)
	startupClusterEnv    config.RuntimeSettings
	startupClusterValues config.RuntimeSettings
	// settingsHooks run with every settings change put into effect here.
	settingsHooks settingsHooks
	// watchdogReady is set once the boot watchdog exists, so a cluster
	// settings change before it only updates the config.
	watchdogReady atomic.Bool

	// Upgrade checker (background service for detecting backend upgrades)
	upgradeChecker *UpgradeChecker
	// modelUpdates is the update check of gallery models; nil without model
	// galleries.
	modelUpdates *modelupdates.Service
	// modelUpgrader runs model upgrades; nil without model galleries.
	modelUpgrader *modelupdates.Upgrader

	// upgradeRuns owns the server-owned upgrade runs; nil when they could not
	// start. upgradeRunsStop stops its sweep and runners and closes a
	// database opened for it. See upgrade_runs.go.
	upgradeRuns     atomic.Pointer[upgraderun.Service]
	upgradeRunsStop func()
	// localHistory is the stored history of this machine in single mode, and
	// workerHistoryStop writes what is left and closes the recorder. Both are
	// set once at start (worker_history.go).
	localHistory      *hosthistory.Service
	workerHistoryStop func()
	addonRunUpgrader  *addonendpoints.QueuedUpgrader
	// upgradeRunTweak changes the options of the service before it starts;
	// tests set it to hand in fake checks and job paths.
	upgradeRunTweak func(*upgraderun.Options)
	// addonRunService replaces the upgrade runs of the add-on operations in
	// specs, which cannot open the run store.
	addonRunService addonRuns
	// addonInstallMu makes the check and the enqueue of an add-on model
	// install one step.
	addonInstallMu sync.Mutex

	// autoRuns starts the upgrade runs of the automatic update passes; made
	// on first use (autoRunner).
	autoRuns       *autoRunner
	autoRunnerOnce sync.Once
	// opCache is the cache of /api/operations the HTTP layer built; see
	// SetOperationCache.
	opCache atomic.Pointer[galleryop.OpCache]
	// changeLogStop ends the upkeep of the change log; nil without one.
	changeLogStop func()

	// LocalAI Assistant in-process MCP server. nil until initialised in start() after galleryService, and
	// when that initialisation fails.
	localAIAssistant *mcpTools.LocalAIAssistantHolder

	// assistantClient is the concrete inproc client backing localAIAssistant.
	// start() constructs it before failoverManager exists (see New() in
	// startup.go), so New() sets assistantClient.Failover once the manager
	// is built, using this field to reach back into the already-registered
	// MCP tool set. nil until start() builds it.
	assistantClient *localaiInproc.Client

	// startupComplete flips to true once New() has finished its whole startup
	// sequence. It backs the /readyz probe.
	//
	// The expensive step is the model preload: since #10949 it materializes
	// HuggingFace artifacts for managed backends, which is tens of GB for a
	// large model (31 GB observed on a live cluster). Tracking it explicitly
	// means readiness reports lifecycle state instead of "the handler was
	// reachable", so a replica that is still starting can be kept out of a
	// load balancer's rotation.
	startupComplete atomic.Bool

	// collectionsPending is true from AwaitCollections until StartCollections
	// returns. The collections start after the server listens, so for a few
	// seconds /api/collections answers 503; /readyz waits for them.
	collectionsPending atomic.Bool

	// draining is set when shutdown starts; see BeginDrain.
	draining atomic.Bool

	shutdownOnce sync.Once
}

// WebSocketTickets returns this frontend's short-lived upgrade ticket store.
func (a *Application) WebSocketTickets() *auth.WebSocketTickets {
	a.webSocketTicketsOnce.Do(func() { a.webSocketTickets = auth.NewWebSocketTickets() })
	return a.webSocketTickets
}

// Ready reports whether the application has finished starting up and can serve
// traffic. It backs the /readyz probe and is safe to call from any goroutine,
// including while startup is still running.
func (a *Application) Ready() bool {
	return a.startupComplete.Load() && !a.collectionsPending.Load() && !a.draining.Load()
}

// Unavailable returns why this process must not take traffic although it has
// started, or "" when it may. In distributed mode a frontend or a chat worker
// that has a NATS server configured and does not reach it is unavailable: it
// keeps listening and publishing on PostgreSQL, but it does not hear the
// broadcasts that the others publish on NATS, so /readyz drains it until NATS
// is back.
func (a *Application) Unavailable() string {
	if err := a.Distributed().Unready(); err != nil {
		return err.Error()
	}
	return ""
}

// BeginDrain makes Ready report false for good. The process calls it when
// shutdown starts, so /readyz tells a load balancer to stop sending new
// requests while in-flight ones finish.
func (a *Application) BeginDrain() { a.draining.Store(true) }

// Draining reports whether shutdown has started.
func (a *Application) Draining() bool { return a.draining.Load() }

// AwaitCollections makes Ready wait until StartCollections has returned,
// whether it started the service or failed. The process calls it before the
// server listens, and only when it will start the collections.
func (a *Application) AwaitCollections() {
	if a.applicationConfig.Collections.Enabled {
		a.collectionsPending.Store(true)
	}
}

// markStartupComplete flips the application to ready. Called once, at the very
// end of New(), so every startup step — model preload included — has finished
// before the process advertises itself as able to serve.
func (a *Application) markStartupComplete() { a.startupComplete.Store(true) }

func newApplication(appConfig *config.ApplicationConfig) *Application {
	corebackend.ConfigureGlobalBackendAdmission(appConfig.MaxConcurrentBackendRequests)
	trace.ConfigureBackendTraceMaxInFlight(appConfig.MaxConcurrentBackendRequests)
	ml := model.NewModelLoader(appConfig.SystemState)

	// Apply the per-model load-failure cooldown (0 disables). Set here rather
	// than in the watchdog block so it takes effect regardless of whether the
	// watchdog/LRU limiter is enabled.
	ml.SetLoadFailureCooldown(appConfig.ModelLoadFailureCooldown, 0)

	// Close MCP sessions when a model is unloaded (watchdog eviction, manual shutdown, etc.)
	ml.OnModelUnload(func(modelName string) {
		mcpTools.CloseMCPSessions(modelName)
	})

	// Record a model_load backend trace for every real backend load, so the
	// Traces UI shows which backend runtime served each model and how long
	// the load took. Load failures are traced by the modality wrappers.
	ml.SetLoadLifecycleObserver(corebackend.ModelLoadTraceObserver(appConfig))

	// Remember when each model was last used, for the disk reclaim feature.
	// Per instance: it lives in the models directory of this process.
	var usage *modelusage.FileTracker
	if modelsPath := appConfig.SystemState.Model.ModelsPath; modelsPath != "" {
		usage = modelusage.NewFileTracker(modelsPath)
		usage.Start(context.Background())
		ml.SetUsageRecorder(usage)
	}

	app := &Application{
		modelUsage: usage,
		reclaimer:  reclaim.NewEnforcer(appConfig.ReclaimSettingsSource()),
		backendLoader: config.NewModelConfigLoader(
			appConfig.SystemState.Model.ModelsPath,
			config.WithArtifactMaterializer(appConfig.ModelArtifactMaterializer),
			config.WithReloadDiagnostics(appConfig.DiagnosticsRecorder),
			config.WithPreloadDisplay(appConfig.ModelPreloadRenderMode, appConfig.DisableModelPreloadColor),
		),
		modelLoader:        ml,
		applicationConfig:  appConfig,
		templatesEvaluator: templates.NewEvaluator(appConfig.SystemState.Model.ModelsPath),
		voiceProfileStore: voiceprofile.NewStore(appConfig.DataPath,
			voiceprofile.WithUserLimits(appConfig.VoiceProfilesPerUser, appConfig.VoiceProfileBytesPerUser)),
		// KNN corpus files live under <state dir>/router-corpus (same
		// DataPath → DynamicConfigsDir precedence the agent pool uses).
		routerCorpus: corpus.NewManager(filepath.Join(
			cmp.Or(appConfig.DataPath, appConfig.DynamicConfigsDir, "."), "router-corpus")),
	}

	// Face-recognition registry backed by LocalAI's built-in vector store.
	// The resolver closes over the ModelLoader so the Registry stays
	// decoupled from loader plumbing; swapping in a postgres-backed
	// implementation later is a single construction change here.
	//
	// `faceStoreName` is the default namespace passed to StoreBackend when
	// the request doesn't override it. Face and voice MUST use distinct
	// namespaces — the local-store gRPC surface rejects mixed dimensions
	// inside one namespace ("Try to add key with length N when existing
	// length is M"). ArcFace buffalo_l produces 512-dim embeddings while
	// ECAPA-TDNN produces 192-dim; enrolling one after the other into a
	// shared namespace is exactly how we hit that error.
	const (
		faceStoreName  = "localai-face-biometrics"
		voiceStoreName = "localai-voice-biometrics"
	)
	faceStoreResolver := func(_ context.Context, storeName string) (pkggrpc.Backend, error) {
		return corebackend.StoreBackend(ml, appConfig, app.backendLoader, storeName, "")
	}
	app.faceRegistry = facerecognition.NewStoreRegistry(faceStoreResolver, faceStoreName, faceEmbeddingDim)

	// Voice (speaker) recognition registry — same plumbing, separate
	// namespace so embedding spaces stay isolated (a face vector and a
	// speaker vector are not comparable and differ in dimensionality).
	// The registry also splits its store per embedding dimension, so speaker
	// encoders of different sizes can coexist.
	voiceStoreResolver := func(_ context.Context, storeName string) (pkggrpc.Backend, error) {
		return corebackend.StoreBackend(ml, appConfig, app.backendLoader, storeName, "")
	}
	app.voiceRegistry = voicerecognition.NewStoreRegistry(voiceStoreResolver, voiceStoreName, voiceEmbeddingDim)

	return app
}

func (a *Application) ModelConfigLoader() *config.ModelConfigLoader {
	return a.backendLoader
}

// ModelUsage returns the tracker of last use times, or nil when the models
// directory is not set.
func (a *Application) ModelUsage() modelusage.Tracker {
	if a.modelUsage == nil {
		return nil
	}
	return a.modelUsage
}

// Reclaimer returns the storage reclaim enforcer. It is never nil.
func (a *Application) Reclaimer() *reclaim.Enforcer {
	return a.reclaimer
}

func (a *Application) ModelLoader() *model.ModelLoader {
	return a.modelLoader
}

func (a *Application) ApplicationConfig() *config.ApplicationConfig {
	return a.applicationConfig
}

func (a *Application) TemplatesEvaluator() *templates.Evaluator {
	return a.templatesEvaluator
}

func (a *Application) GalleryService() *galleryop.GalleryService {
	return a.galleryService
}

// ModelUpdates returns the update check of gallery models, or nil when no
// model gallery is configured.
func (a *Application) ModelUpdates() *modelupdates.Service {
	return a.modelUpdates
}

func (a *Application) UpgradeChecker() *UpgradeChecker {
	return a.upgradeChecker
}

// LocalAIAssistant returns the in-process MCP holder used by the chat handler
// when an admin opts into the assistant modality. Returns nil when the feature
// is disabled at startup.
func (a *Application) LocalAIAssistant() *mcpTools.LocalAIAssistantHolder {
	return a.localAIAssistant
}

// distributedDB returns the PostgreSQL database for distributed coordination,
// or nil in standalone mode.
func (a *Application) distributedDB() *gorm.DB {
	if a.distributed != nil {
		return a.authDB
	}
	return nil
}

// FaceRegistry returns the face-recognition registry used for 1:N
// identification. The current implementation is backed by the
// in-memory local-store backend; see core/services/facerecognition
// for the interface and the postgres TODO.
func (a *Application) FaceRegistry() facerecognition.Registry {
	return a.faceRegistry
}

// VoiceRegistry returns the voice (speaker) recognition registry used
// for 1:N identification. Same in-memory local-store backing as
// FaceRegistry but a separate instance — voice embeddings live in
// their own vector space.
func (a *Application) VoiceRegistry() voicerecognition.Registry {
	return a.voiceRegistry
}

// VoiceProfileStore returns the persistent library of reusable voice-cloning
// references. It is distinct from VoiceRegistry, which stores speaker
// recognition embeddings rather than synthesis reference audio.
func (a *Application) VoiceProfileStore() *voiceprofile.Store {
	return a.voiceProfileStore
}

// AuthDB returns the auth database connection, or nil if auth is not enabled.
func (a *Application) AuthDB() *gorm.DB {
	return a.authDB
}

// MetricsService returns the OTel + Prometheus metric service. nil when
// --disable-metrics is set or initialisation failed at startup.
//
// The service is created in startup.go before any counter is registered
// so that otel.SetMeterProvider runs early enough for the billing
// recorder's counters to bind to the Prom-backed provider rather than
// the no-op global. core/http/app.go reuses this instance instead of
// constructing its own — two providers would orphan one set of counters
// behind whichever provider lost the SetMeterProvider race.
func (a *Application) MetricsService() *monitoring.LocalAIMetricsService {
	return a.metricsService
}

// StatsRecorder returns the billing recorder used by the usage
// middleware. It is non-nil whenever stats are not explicitly disabled
// — i.e., the no-auth single-user path still gets a working recorder
// (in-memory by default). Routes register UsageMiddleware against this
// recorder regardless of auth state.
func (a *Application) StatsRecorder() *billing.Recorder {
	return a.statsRecorder
}

// AuthActive says whether the server authenticates its users: an auth
// database or API keys. When it is false, every request is the one local user.
func (a *Application) AuthActive() bool {
	return a.authDB != nil || len(a.applicationConfig.ApiKeys) > 0
}

// FallbackUser is the synthetic "local" user (role admin) that
// UsageMiddleware uses to attribute requests when no authenticated user is on
// the context. It is set whenever stats are on, also when authentication is on
// (internal callers such as cron flushers have no user), and nil with
// --disable-stats. It is an attribution identity only: code that acts for a
// person must not use it when authentication is on (see AuthActive).
func (a *Application) FallbackUser() *auth.User {
	return a.fallbackUser
}

// PIIRedactor returns the regex-tier PII redactor or nil if PII
// filtering is disabled. The chat-route middleware uses this to apply
// redaction before dispatch.
func (a *Application) PIIRedactor() *pii.Redactor {
	return a.piiRedactor
}

// PIIEvents returns the PII event store. Same nil-when-disabled
// semantics as PIIRedactor; admin REST and MCP read tools call List
// against it.
func (a *Application) PIIEvents() pii.EventStore {
	return a.piiEvents
}

// PIINERResolver returns the resolver the chat PII middleware uses to
// turn a configured detector model name into a ready-to-use NERConfig:
// a token-classifier bound over the shared model loader (lazy — the
// model loads on first Detect) plus the detection policy read from that
// model's own pii_detection block. Unknown names resolve to (zero,
// false) so the middleware fails closed. Pass it via pii.WithNERResolver.
func (a *Application) PIINERResolver() pii.NERDetectorResolver {
	return func(modelName string) (pii.NERConfig, bool) {
		if modelName == "" {
			return pii.NERConfig{}, false
		}
		cfg, ok := a.ModelConfigLoader().GetModelConfig(modelName)
		if !ok {
			return pii.NERConfig{}, false
		}
		if resolved, _, err := a.ModelConfigLoader().ResolveAlias(&cfg); err == nil && resolved.IsFailover() {
			return a.chainNERConfig(resolved)
		}
		return a.nerConfig(cfg, a.nerDetector(cfg)), true
	}
}

// chainNERConfig is the detector of a failover chain: every scan goes through
// the failover plan. Any target can answer a scan, so the policy is the
// strictest of all targets, and the chain's own pii_detection block can only
// tighten it.
func (a *Application) chainNERConfig(chain *config.ModelConfig) (pii.NERConfig, bool) {
	targets := chain.ChainTargets()
	if len(targets) == 0 {
		xlog.Warn("PII detector chain has no target", "chain", chain.Name)
		return pii.NERConfig{}, false
	}
	detector := &chainDetector{app: a, chain: *chain}
	policies := make([]pii.NERConfig, 0, len(targets))
	for _, t := range targets {
		policies = append(policies, a.nerConfig(t, detector))
	}
	own := pii.RestrictionFromRaw(chain.PIIDetectionMinScore(), chain.PIIDetectionDefaultAction(), patternEntityActions(*chain))
	own.ExtendToNextWord = chain.PIIDetectionExtendToNextWord()
	own.ExtendToPreviousWord = chain.PIIDetectionExtendToPreviousWord()
	return pii.Strictest(own, policies...), true
}

type chainDetector struct {
	app   *Application
	chain config.ModelConfig
}

func (d *chainDetector) Detect(ctx context.Context, text string) ([]pii.NEREntity, error) {
	var out []pii.NEREntity
	err := failover.Run(ctx, d.app.failoverManager, d.app.ModelConfigLoader(), d.app.ApplicationConfig(), &d.chain,
		func(ctx context.Context, cfg *config.ModelConfig, _ func()) (err error) {
			out, err = d.app.nerDetector(*cfg).Detect(ctx, text)
			return err
		})
	return out, err
}

// nerDetector binds the detector of one model: the in-process pattern matcher,
// or the token classifier of its backend. A pattern detector that does not
// compile fails closed, so the request is blocked and not silently unscanned.
func (a *Application) nerDetector(cfg config.ModelConfig) pii.NERDetector {
	if cfg.IsPatternDetector() {
		det, err := piidetector.NewPattern(cfg, a.ApplicationConfig())
		if err != nil {
			return pii.NewErrNERDetector(err.Error())
		}
		return det
	}
	return piidetector.New(a.ModelLoader(), cfg, a.ApplicationConfig())
}

// nerConfig pairs a detector with the detection policy of cfg.
func (a *Application) nerConfig(cfg config.ModelConfig, det pii.NERDetector) pii.NERConfig {
	if cfg.IsPatternDetector() {
		return pii.NERConfigFromRaw(
			det,
			0, // patterns are deterministic — no confidence floor
			cfg.PIIDetectionDefaultAction(),
			patternEntityActions(cfg),
			pii.SourcePattern,
		)
	}
	nc := pii.NERConfigFromRaw(
		det,
		cfg.PIIDetectionMinScore(),
		cfg.PIIDetectionDefaultAction(),
		cfg.PIIDetectionEntityActions(),
		pii.SourceNER,
	)
	nc.ExtendToNextWord = cfg.PIIDetectionExtendToNextWord()
	nc.ExtendToPreviousWord = cfg.PIIDetectionExtendToPreviousWord()
	terms, files := cfg.PIIDetectionProtectedTerms()
	nc.ProtectedTerms = pii.LoadProtectedTerms(terms, files, a.ApplicationConfig().SystemState.Model.ModelsPath)
	return nc
}

// patternEntityActions merges a pattern detector's per-pattern Action overrides
// into its entity_actions map. A pattern reports matches under its Name, so a
// per-pattern action is just an entity_actions[Name] entry; explicit
// entity_actions still win if both are set.
func patternEntityActions(cfg config.ModelConfig) map[string]string {
	out := cfg.PIIDetectionEntityActions()
	for _, p := range cfg.PIIDetection.Patterns {
		if p.Action == "" || p.Name == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		if _, exists := out[p.Name]; !exists {
			out[p.Name] = p.Action
		}
	}
	return out
}

// ResolvePIIPolicy resolves the effective request-side PII policy for a
// consuming model, layering the instance-wide default detector
// (PIIDefaultDetectors, set via POST /api/settings) on top of the per-model
// config. It is the single decision point shared by the chat middleware (via
// WithPolicyResolver) and the MITM listener so both agree.
//
//   - enabled: an explicit pii.enabled on the model always wins (true OR
//     false). Otherwise PII is on when the backend defaults it on — today
//     that means cloud-proxy models, which cross the network to a third party.
//   - detectors: the model's own pii.detectors, or — when it lists none — the
//     global PIIDefaultDetectors fallback. This is what makes cloud-proxy/MITM
//     redaction work out of the box.
//
// appConfig is read live, so changes via the settings API take effect on the
// next request without a restart.
func (a *Application) ResolvePIIPolicy(cfg *config.ModelConfig) (enabled bool, detectors []string) {
	if cfg == nil {
		return false, nil
	}
	appCfg := a.ApplicationConfig()

	// PIIIsEnabled already encodes "explicit pii.enabled wins, else backend
	// default (cloud-proxy)" — the single source of that rule.
	enabled = cfg.PIIIsEnabled()
	if !enabled {
		return false, nil
	}

	detectors = cfg.PIIDetectors()
	if len(detectors) == 0 {
		detectors = append([]string(nil), appCfg.PIIDefaultDetectors...)
	}
	return true, detectors // enabled is necessarily true past the !enabled guard
}

// PIIPolicyResolver adapts ResolvePIIPolicy to pii.PolicyResolver for
// pii.WithPolicyResolver. The middleware carries the resolved model config as
// `any` (the MODEL_CONFIG context value, a *config.ModelConfig); this asserts
// it back and applies the instance-wide defaults.
func (a *Application) PIIPolicyResolver() pii.PolicyResolver {
	return func(modelCfg any) (bool, []string) {
		cfg, ok := modelCfg.(*config.ModelConfig)
		if !ok {
			return false, nil
		}
		return a.ResolvePIIPolicy(cfg)
	}
}

// MITMCA returns the cloudproxy MITM proxy's CA, or nil when the
// MITM listener is disabled.
func (a *Application) MITMCA() *mitm.CA { return a.mitmCA.Load() }

// MITMServer returns the running MITM proxy or nil.
func (a *Application) MITMServer() *mitm.Server { return a.mitmServer.Load() }

// MITMHostConflicts returns a snapshot of host→[]model-name pairs that
// are claimed by 2+ model configs. Empty when the 1-to-1 invariant
// holds. Non-empty disables the MITM listener — read by the admin
// status endpoint to explain why.
func (a *Application) MITMHostConflicts() map[string][]string {
	p := a.mitmHostConflicts.Load()
	if p == nil {
		return nil
	}
	return *p
}

// MITMHostOwners returns the host→model-name map, useful for the
// admin status endpoint. The lookup is recomputed on each call to
// stay current with model-config edits without needing a
// MITMRestart.
func (a *Application) MITMHostOwners() map[string]string {
	if a.backendLoader == nil {
		return nil
	}
	return a.backendLoader.MITMHostOwners().Owners
}

// RouterDecisions returns the routing decision store. nil when stats
// are disabled (--disable-stats), unless WithRouterDecisionLog explicitly
// retains the log. A nil store skips logging but still rewrites requests.
func (a *Application) RouterDecisions() router.DecisionStore {
	return a.routerDecisions
}

// RouterClassifierRegistry returns the process-wide classifier cache.
// Shared between the OpenAI and Anthropic route middlewares so the
// admin stats endpoint sees every live classifier — and so a
// classifier built on the OpenAI route is reused on Anthropic.
func (a *Application) RouterClassifierRegistry() *router.Registry {
	return a.routerRegistry
}

// AdmissionLimiter returns the per-model admission limiter. The
// admission middleware uses it to gate concurrent requests; the
// admin status surface reads InFlight/Capacity from it for live
// load visibility.
func (a *Application) AdmissionLimiter() *admission.Limiter {
	return a.admissionLimiter
}

// FailoverManager serves failover chains. Never nil after New.
func (a *Application) FailoverManager() *failover.Manager { return a.failoverManager }

// StartupConfig returns the original startup configuration (from env vars, before file loading)
func (a *Application) StartupConfig() *config.ApplicationConfig {
	return a.startupConfig
}

// Distributed returns the distributed services, or nil if not in distributed mode.
func (a *Application) Distributed() *DistributedServices {
	return a.distributed
}

// Workers returns the worker pool of a single-machine instance that accepts
// workers (--accept-workers), or nil. It is nil in distributed mode too: there
// the workers belong to Distributed().
//
// Code that must work with workers in both forms asks for the piece it needs
// (WorkerRegistry, WorkerControl), not for the mode.
//
// It never builds the pool. In auto mode it is nil until EnsureWorkers built
// the pool.
func (a *Application) Workers() *WorkerPool {
	return a.workers.Load()
}

// WorkerRegistry returns the registry of the workers, of distributed mode or
// of the worker pool, or nil on an instance with no workers.
func (a *Application) WorkerRegistry() *nodes.NodeRegistry {
	switch {
	case a.distributed != nil:
		return a.distributed.Registry
	case a.Workers() != nil:
		return a.Workers().Registry
	}
	return nil
}

// WorkerControl returns what sends the control verbs to the workers, of
// distributed mode or of the worker pool, or nil on an instance with no
// workers.
func (a *Application) WorkerControl() nodes.NodeControl {
	switch {
	case a.distributed != nil:
		return a.distributed.Unloader
	case a.Workers() != nil:
		return a.Workers().Unloader
	}
	return nil
}

// IsDistributed returns true if the application is running in distributed mode.
func (a *Application) IsDistributed() bool {
	return a.distributed != nil
}

// Shutdown stops backend gRPC processes and distributed services
// synchronously on the caller's stack. The context-cancel goroutine wired
// in New does the same work asynchronously, which races test-binary exit
// and CLI shutdown — orphaning spawned mock-backend / llama.cpp / etc.
// children to init. Callers that need a guarantee that cleanup has
// finished before they proceed (AfterSuite/AfterEach, signal handlers)
// must call this. Safe to call multiple times.
func (a *Application) Shutdown() error {
	var err error
	a.shutdownOnce.Do(func() {
		if a.reclaimer != nil {
			a.reclaimer.Stop()
		}
		if a.modelUsage != nil {
			if cerr := a.modelUsage.Close(); cerr != nil {
				xlog.Warn("Cannot write the model usage file on shutdown", "error", cerr)
			}
		}
		if a.remotesStop != nil {
			a.remotesStop()
		}
		a.StopP2PNet()
		// A chat worker stops taking starts first: a start that arrived now
		// would meet a closing service. Its running turns end as interrupted.
		a.stopChatWorker()
		a.stopAddonHostOps()
		// No event is delivered to an add-on from here on.
		a.addonDeliveryRuns.stop()
		// No reminder is sent from here on.
		a.stopAddonReminders()
		if a.studioMCPConns != nil {
			a.studioMCPConns.Close()
		}
		if a.studioConnectorsStop != nil {
			a.studioConnectorsStop()
		}
		// The migration writes the connector store under DataPath: it ends
		// before Shutdown returns, so whoever removes the directory next does
		// not race its last write.
		if a.bindingCapsStop != nil {
			a.bindingCapsStop()
			<-a.bindingCapsDone
		}
		// The refresh loop of the plugins fetches into DataPath and writes
		// the package files: it ends before Shutdown returns, for the same
		// reason.
		if a.pluginsStop != nil {
			a.pluginsStop()
			<-a.pluginsDone
		}
		if a.studioConnectors != nil {
			a.studioConnectors.Close()
		}
		if a.studioJobsStop != nil {
			a.studioJobsStop()
		}
		if a.studioJobs != nil {
			a.studioJobs.Close()
		}
		if a.studioTriggersStop != nil {
			a.studioTriggersStop()
		}
		if a.studioTriggers != nil {
			a.studioTriggers.Close()
		}
		if a.studioWorkflowsStop != nil {
			a.studioWorkflowsStop()
		}
		if a.studioWorkflows != nil {
			a.studioWorkflows.Close()
		}
		if a.studioLoopsStop != nil {
			a.studioLoopsStop()
		}
		if a.studioLoops != nil {
			a.studioLoops.Close()
		}
		if a.studioHandoversStop != nil {
			a.studioHandoversStop()
		}
		if a.studioHandovers != nil {
			a.studioHandovers.Close()
		}
		if a.notifyPusher != nil {
			a.notifyPusher.Close()
		}
		a.closeStudioLocks() // after both hosts: a running host would take a released lock back
		if a.studioHostExec != nil {
			_ = a.studioHostExec.Close(context.Background())
		}
		if a.studioService != nil {
			_ = a.studioService.Close(context.Background())
		}
		if svc := a.collectionsService.Load(); svc != nil {
			svc.Close()
		}
		if a.studioTempDir != "" {
			_ = os.RemoveAll(a.studioTempDir)
		}
		// Before the folders go: a pass in flight would write into them.
		if a.studioTextIndexStop != nil {
			a.studioTextIndexStop()
		}
		if c, ok := a.studioStore.(io.Closer); ok {
			_ = c.Close() // ends the background indexing of earlier chats
		}
		if a.studioFilesIndex != nil {
			_ = a.studioFilesIndex.Close()
		}
		if a.studioFilesTemp != "" {
			_ = os.RemoveAll(a.studioFilesTemp)
		}
		if a.addonServer != nil {
			_ = a.addonServer.Close()
		}
		if a.addonStore != nil {
			_ = a.addonStore.Close()
		}
		if a.addonHostSettingsClose != nil {
			a.addonHostSettingsClose()
		}
		if a.addonManager != nil {
			err = a.addonManager.Close()
		}
		a.closeAddonHostGrants()
		// Before distributed shutdown: the sync's subscriptions live on the
		// NATS connection that closes there.
		a.stopFailoverDistributed()
		a.stopClusterSettings()
		a.stopUpgradeRuns()
		a.stopChangeLog()
		// Before the database of a cluster closes: it writes what is left.
		a.stopWorkerHistory()
		// Before the backends of this process stop: the worker of a join
		// drains its node on the other instance first.
		a.stopInstanceJoin()
		a.distributed.Shutdown()
		a.shutdownWorkers()
		if a.modelLoader != nil {
			a.modelLoader.NoteShutdown()
			err = errors.Join(err, a.modelLoader.StopAllGRPC())
			a.modelLoader.BackendLogs().Close()
		}
		if a.voiceProfileStore != nil {
			if closeErr := a.voiceProfileStore.Close(); err == nil {
				err = closeErr
			}
		}
		// Last, so traces of work that ended during shutdown still persist.
		// The trace consumers are process-wide and write after the request
		// returns; without this a write lands in DataPath after Shutdown and
		// races whoever removes the directory next. Release before closing,
		// so no store is reopened under DataPath in between.
		if a.applicationConfig != nil && a.applicationConfig.DataPath != "" {
			trace.ReleaseBackendTracePersistence(a.applicationConfig.DataPath)
			tracepersist.CloseUnder(a.applicationConfig.DataPath)
		}
		// Keep recording until the server has drained its last request.
		if a.metricsService != nil {
			err = errors.Join(err, a.metricsService.Shutdown())
		}
		// Last: give the trace exporter a bounded window to flush the spans
		// buffered during this shutdown, without holding the process open.
		if a.telemetryService != nil {
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = errors.Join(err, a.telemetryService.Shutdown(flushCtx))
			cancel()
		}
	})
	return err
}

// waitForHealthyWorker blocks until at least one healthy backend worker is registered.
// This prevents the agent pool from failing during startup when workers haven't connected yet.
func (a *Application) waitForHealthyWorker() {
	maxWait := a.applicationConfig.Distributed.WorkerWaitTimeoutOrDefault()
	const basePoll = 2 * time.Second

	xlog.Info("Waiting for at least one healthy backend worker before starting agent pool")
	deadline := time.Now().Add(maxWait)

	for time.Now().Before(deadline) {
		registered, err := a.distributed.Registry.List(context.Background())
		if err == nil {
			for _, n := range registered {
				if n.NodeType == nodes.NodeTypeBackend && n.Status == nodes.StatusHealthy {
					xlog.Info("Healthy backend worker found", "node", n.Name)
					return
				}
			}
		}
		// Add 0-1s jitter to prevent thundering-herd on the node registry
		// #nosec G404 -- jitter only spreads retries, it is not security sensitive.
		jitter := time.Duration(rand.Int64N(int64(time.Second)))
		select {
		case <-a.applicationConfig.Context.Done():
			return
		case <-time.After(basePoll + jitter):
		}
	}
	xlog.Warn("No healthy backend worker found after waiting, proceeding anyway")
}

// InstanceID returns the unique identifier for this frontend instance.
func (a *Application) InstanceID() string {
	return a.applicationConfig.Distributed.InstanceID
}

func (a *Application) start() (startErr error) {
	if err := a.startAddons(); err != nil {
		return err
	}
	defer func() {
		if startErr != nil && a.addonManager != nil {
			_ = a.addonManager.Close()
		}
	}()

	galleryService := galleryop.NewGalleryService(a.ApplicationConfig(), a.ModelLoader())
	err := galleryService.Start(a.ApplicationConfig().Context, a.ModelConfigLoader(), a.ApplicationConfig().SystemState)
	if err != nil {
		return err
	}

	a.galleryService = galleryService

	// LocalAI Assistant: in-process MCP server exposing admin tools. Initialised
	// once at startup and reused across chat sessions that opt in via metadata.
	holder := mcpTools.NewLocalAIAssistantHolder()
	var nodeRegistry *nodes.NodeRegistry
	if a.distributed != nil {
		nodeRegistry = a.distributed.Registry
	}
	assistantClient := localaiInproc.New(
		a.applicationConfig,
		a.applicationConfig.SystemState,
		a.backendLoader,
		a.modelLoader,
		a.galleryService,
		nodeRegistry,
	)
	assistantClient.ModelRevisionLifecycle = a.ModelRevisionLifecycle
	// Read at each call: the history starts after the assistant is built.
	assistantClient.WorkerHistory = a.WorkerHistory
	// Wire usage tracking so the assistant's get_usage_stats tool
	// returns real data; nil values keep the tool returning a clear
	// "unavailable" error if startup ran with --disable-stats.
	assistantClient.StatsRecorder = a.statsRecorder
	assistantClient.FallbackUser = a.fallbackUser
	// Only a server without authentication has a single local user. With
	// authentication on, a client tool call without a user fails.
	assistantClient.SingleUser = !a.AuthActive()
	// The chats start after the assistant, so the shared folder tools
	// look the service up at each call.
	assistantClient.ModelSearch = a.ModelSearch
	assistantClient.SharedFolders = func() *sharedfolders.Service {
		if svc := a.StudioService(); svc != nil {
			return svc.SharedFolders()
		}
		return nil
	}
	assistantClient.Chats = a.StudioService
	assistantClient.AuthDB = a.AuthDB
	assistantClient.AddonMetas = a.InstalledAddonMeta
	assistantClient.SaveUserAddons = a.SaveUserAddons
	// The Plugins service starts after the assistant; the tool reads it at
	// each call. An install it queues shows in /api/operations like one
	// from the REST API.
	assistantClient.Plugins = a.Plugins
	assistantClient.PluginJobs = func(pluginID, jobID string) {
		if c := a.operationCache(); c != nil && jobID != "" {
			c.Set(galleryop.PluginOpKey(pluginID), jobID)
		}
	}
	assistantClient.GalleryJobs = func(element, jobID string, backend bool) {
		switch c := a.operationCache(); {
		case c == nil:
		case backend:
			c.SetBackend(element, jobID)
		default:
			c.Set(element, jobID)
		}
	}
	// The client tools reach the API in memory, as the acting user, with
	// the transport the chats use. The provider is built before the
	// assistant but is read at each call.
	assistantClient.Transport = func() *provider.Transport {
		if a.studioProvider == nil {
			return nil
		}
		return a.studioProvider.Transport()
	}
	assistantClient.VisionModel = func(context.Context) (string, bool) {
		return a.studioVisionModel("")
	}
	if a.backendLibrary != nil {
		assistantClient.BackendLibrary = libraryInstallNoProgress{in: a.backendLibrary, jobs: a.LibraryJobs, gallery: a.GalleryService}
	}
	assistantClient.UpdatesChecker = func() localaiInproc.BackendUpdatesSource {
		if a.upgradeChecker == nil {
			return nil
		}
		return a.upgradeChecker
	}
	assistantClient.ModelUpdatesService = a.ModelUpdates
	assistantClient.ModelUpgrader = a.ModelUpgrader
	assistantClient.PreviousVersions = a.PreviousVersions
	assistantClient.UpgradeRunService = a.UpgradeRuns
	// The same early refusal as the backend upgrade routes.
	assistantClient.BackendUpgradeGuard = func() *backendupdates.UpgradeGuard {
		if a.galleryService == nil {
			return nil
		}
		var src backendupdates.UpgradeInfoSource
		if a.upgradeChecker != nil {
			src = a.upgradeChecker
		}
		return backendupdates.NewUpgradeGuard(func() (gallery.SystemBackends, error) {
			manager := a.galleryService.BackendManager()
			if manager == nil {
				return nil, backendupdates.ErrNoBackendManager
			}
			return manager.ListBackends()
		}, src)
	}
	if a.distributed != nil && a.distributed.Unloader != nil {
		assistantClient.LoadStopper = a.distributed.Unloader
	}
	if a.distributed != nil && a.distributed.Settings != nil {
		assistantClient.CarrierWeights = a.distributed.Settings
	}
	// PII filter — same nil-or-real wiring.
	assistantClient.PIIRedactor = a.piiRedactor
	assistantClient.PIIEvents = a.piiEvents
	assistantClient.RouterDecisions = a.routerDecisions
	// The prompt cache goes through the same seam as the REST routes.
	assistantClient.PromptCache = a
	assistantClient.Reclaim = a.reclaimer
	assistantClient.NodeStorage = a.NodeStorage()
	// Router corpus tools — same factories the RouteModel middleware
	// uses, so the assistant and the request path agree on store
	// namespaces and model resolution.
	assistantClient.RouterCorpus = a.RouterCorpus()
	assistantClient.RouterEmbedder = a.Embedder
	assistantClient.RouterEmbedderFingerprint = a.EmbedderFingerprint
	assistantClient.RouterVectorStore = a.VectorStore
	// The memory settings go where POST /api/settings sends them.
	assistantClient.MemorySettings = a.UpdateMemorySettings
	assistantClient.RuntimeSettings = a.UpdateRuntimeSettings
	// Failover chains: failoverManager does not exist yet at this point
	// in startup (New() in startup.go builds it after start() returns),
	// so it can't be wired here like the fields above. New() sets
	// assistantClient.Failover directly once the manager is built;
	// stash the client so it can reach back into it.
	a.assistantClient = assistantClient
	if err := holder.Initialize(a.applicationConfig.Context, assistantClient, localaitools.Options{}); err != nil {
		// Why log+continue instead of fail: the assistant is an optional
		// feature; a failure here must not take down the whole server.
		xlog.Warn("LocalAI Assistant initialisation failed; feature unavailable", "error", err)
	} else {
		a.localAIAssistant = holder
		// Tear the in-memory transport pair down on SIGINT/SIGTERM so the
		// goroutine ends cleanly. Mirrors how core/http/endpoints/mcp/tools.go
		// closes its per-model MCP sessions on graceful termination.
		signals.RegisterGracefulTerminationHandler(func() {
			_ = holder.Close()
		})
	}

	return nil
}

// CollectionsService returns the knowledge-base collections of the server, or
// nil while they start or when the feature is off.
func (a *Application) CollectionsService() *collections.Service { return a.collectionsService.Load() }

// StartCollections starts the collections service. Like the agent pool it runs
// after the HTTP server is listening, because the vector engines call the
// embeddings API while they open a collection.
func (a *Application) StartCollections() {
	defer a.collectionsPending.Store(false)
	if !a.applicationConfig.Collections.Enabled {
		return
	}
	var bus messaging.Broadcaster
	if d := a.Distributed(); d != nil {
		if d.Registry != nil {
			a.waitForHealthyWorker()
		}
		if d.Broadcaster != nil {
			bus = d.Broadcaster
		}
	}
	svc, err := collections.New(a.applicationConfig, bus, a.collectionsOptions()...)
	if err != nil {
		xlog.Error("Failed to start the collections service", "error", err)
		return
	}
	a.collectionsService.Store(svc)
	a.warnUnownedCollections()
}

// collectionsOptions makes the collections reach the embeddings route inside the
// process, as a service user, so they work with user accounts and no static API
// key. Without the studio provider the service calls the API over the network.
func (a *Application) collectionsOptions() []collections.Option {
	sp := a.StudioProvider()
	if sp == nil {
		return nil
	}
	svcUser := &auth.User{ID: "collections-service", Name: "Collections", Role: auth.RoleAdmin, Status: auth.StatusActive}
	return []collections.Option{collections.WithHTTPClient(sp.Transport().Client(svcUser))}
}

// AddonManager is nil unless the deployment explicitly enables addons.
func (a *Application) AddonManager() *addons.Manager { return a.addonManager }

// BackendLibrary installs backends from the library entries of kind backend.
// It is nil unless this instance owns the add-on libraries.
func (a *Application) BackendLibrary() *backendlib.Installer { return a.backendLibrary }

// LibraryJobs runs the library installs of this node: the install route, the
// library items of upgrade runs and the Assistant's install all go through it,
// so one install of a backend name runs at a time. nil without a backend
// library.
func (a *Application) LibraryJobs() *backendlib.JobRunner {
	lib := a.BackendLibrary()
	if lib == nil {
		return nil
	}
	a.libraryJobsMu.Lock()
	defer a.libraryJobsMu.Unlock()
	if a.libraryJobs == nil || a.libraryJobsFor != lib {
		a.libraryJobs, a.libraryJobsFor = &backendlib.JobRunner{Install: lib.Install}, lib
	}
	return a.libraryJobs
}

// AddonSources exposes owner-only source administration and explicit live refresh.
// Forwarders never load source configuration or perform catalog I/O.
func (a *Application) AddonSources() *catalog.Sources { return a.addonSources }

func (a *Application) startAddons() error {
	c := a.applicationConfig.Addons
	seeds := a.applicationConfig.AddonPreinstall
	if len(seeds.Addons) > 0 {
		// Refused rather than skipped: a deployment that asked for add-ons
		// must not come up without them and without a word.
		if a.applicationConfig.Distributed.Enabled || c.IsFrontend() || c.DedicatedOwner {
			return errors.New("the add-on preinstall file works on a single node only: remove it in distributed mode and with the owner and frontend add-on roles")
		}
		if !c.Enabled && c.Unwritable {
			// A failed preinstall never stops the start. There is no add-on
			// owner to list it, so the log is the report.
			for _, e := range seeds.Addons {
				xlog.Error("Could not preinstall an add-on: LocalAI cannot write the add-on folder", "addon", e.ID)
			}
			return nil
		}
		if !c.Enabled {
			return errors.New("the add-on preinstall file is set while add-ons are turned off")
		}
	}
	if !c.Enabled {
		return nil
	}
	if a.addonManager != nil {
		return addons.ErrConflict
	}
	mode := a.AddonOwnershipMode()
	if mode != auth.AddonModeNamedUser && mode != auth.AddonModeLocalOwner {
		return addons.ErrConfiguration
	}
	if c.Transport != nil {
		switch mode {
		case auth.AddonModeLocalOwner:
			// The HTTP layer checked the caller's role when an account database
			// exists; here the only principal is the local owner.
			c.AdminCheck = func(_ context.Context, actor contract.Actor) error { return auth.ValidateLocalOwnerActor(actor) }
		default:
			if a.authDB == nil {
				return addons.ErrForbidden
			}
			c.AdminCheck = func(ctx context.Context, actor contract.Actor) error {
				return auth.ValidateAddonActor(ctx, a.authDB, actor, true)
			}
		}
	}
	a.addonAdminCheck = c.AdminCheck
	owner := addons.OwnerConfig{InstanceID: c.InstanceID, OwnerID: c.OwnerID, OwnerAddress: c.OwnerAddress, StorageID: c.StorageID, Root: c.Root, SharedStorage: c.SharedStorage}
	var cat catalog.Catalog
	var installer *packages.Installer
	// Replicas must not load even source metadata from the owner's volume.
	if c.InstanceID == c.OwnerID && c.OwnerID != "" {
		if err := validateAddonSettingsRoot(c.Root); err != nil {
			return err
		}
		if c.AdminCheck == nil {
			return addons.ErrForbidden
		}
		sources, err := catalog.NewSources(filepath.Join(c.Root, "sources.json"), c.AdminCheck, catalog.CredentialResolver{})
		if err != nil {
			return err
		}
		var defaults []catalog.Source
		if c.OfficialLibrary {
			defaults = append(defaults, catalog.OfficialLibrary())
		}
		if c.OfficialBackendLibrary {
			defaults = append(defaults, library.DefaultBackendLibrary())
		}
		sources.SetOfficial(a.applicationConfig.OfficialLibraries)
		if len(defaults) > 0 {
			if _, err = sources.SeedDefaults(defaults...); err != nil {
				return err
			}
		}
		host := c.Host
		if host == (contract.HostCompatibility{}) {
			host = contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion, DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: runtime.GOOS, Arch: runtime.GOARCH}
		}
		cat = catalog.Catalog{Sources: sources, TargetOS: host.OS, TargetArch: host.Arch}
		installer = &packages.Installer{Root: filepath.Join(c.Root, "packages"), Catalog: cat, Host: host}
	}
	m, err := addons.NewManager(a.applicationConfig.Context, owner, cat, installer, c.AdminCheck)
	if err != nil {
		return err
	}
	m.SetPackageChanged(func(ch addons.PackageChange) {
		if cache := a.operationCache(); cache != nil {
			cache.ResolveAddonFailure(ch.AddonID)
		}
		if gs := a.GalleryService(); gs != nil {
			action := ch.Action
			if action == "uninstall" {
				action = galleryop.ActionRemove
			}
			gs.NoteAddonChange(ch.AddonID, action, ch.From, ch.To, changeorigin.OfAddonActor(ch.Actor))
		}
	})
	if c.RequireVerifiedManualFiles {
		m.RequireVerifiedFiles()
	}
	started := false
	defer func() {
		if !started {
			// The policy must stop accepting transactions before the manager
			// releases the owner's storage guard, on every startup failure.
			if a.addonHostSettingsClose != nil {
				a.addonHostSettingsClose()
			}
			_ = m.Close()
			a.closeAddonHostGrants()
		}
	}()
	if c.InstanceID == c.OwnerID && c.Transport != nil {
		if err = a.openAddonHostSettings(); err != nil {
			return err
		}
	}
	if c.InstanceID == c.OwnerID && c.Root != "" {
		a.openAddonHostGrants(c.Root)
		a.addonGrants.bind(m)
	}
	// Without an account database there are no users to restrict.
	if a.authDB != nil {
		m.SetAccessOf(auth.NewManagerAddonAccessOf(a.authDB, mode))
	}
	m.SetHostOps(a.applicationConfig.AddonHostOps)
	m.SetAuthority(a.addonAuthority())
	m.SetGrantStore(a.addonGrantStore)
	// What people delegated to an add-on goes with its grants at uninstall.
	if c.InstanceID == c.OwnerID {
		if store, derr := a.AddonDelegationsStore(); derr == nil {
			m.SetAddonRecords(addonRecords{Store: store, a: a})
		} else {
			xlog.Warn("Add-on delegations are not removed at uninstall: the store cannot be opened", "error", derr)
		}
	}
	a.openAddonCredentials(m, cat.Sources)
	if c.InstanceID == c.OwnerID {
		// Data recovery sits beside the manager: an upgrade of an add-on that
		// has data goes through it, and its journals are settled before any
		// process starts. It gets the owner's policy once that exists.
		account := func(context.Context, string) error { return gateway.ErrForbidden }
		if a.AddonOwnershipMode() != auth.AddonModeLocalOwner && a.authDB != nil {
			users := auth.NewAddonUsers(a.authDB)
			account = users.Active
		}
		rec, rerr := recovery.New(recovery.Config{
			Root: c.Root, Host: m.RecoveryHost(), Admin: c.AdminCheck, Account: account,
			Bindings:        a.PortableBindings,
			SplitConnectors: a.applicationConfig.Distributed.Enabled || c.DedicatedOwner,
			Access: func(ctx context.Context, user, id string) error {
				allow, e := auth.AddonFeatureAccessOf(ctx, a.authDB, user)
				if e != nil {
					return e
				}
				return allow(id)
			},
			Agent: func(ctx context.Context, user, id string) error {
				if a.studioAgents == nil {
					return recovery.ErrUnavailable
				}
				if user == auth.AddonLocalOwnerID {
					user = "anonymous"
				}
				_, err := a.studioAgents.Get(ctx, user, id)
				return err
			},
			SelectionsDir: filepath.Join(c.Root, "selections"),
			Retention:     recovery.Retention{Keep: c.BackupKeep, MaxAge: c.BackupMaxAge},
		})
		if rerr != nil {
			return rerr
		}
		m.SetRecovery(rec)
		// The update check reads the libraries and the journal the owner
		// holds; it applies nothing, and its cache is bounded.
		m.EnableUpdates(updates.Config{TTL: c.UpdateCacheTTL, MinRefresh: c.UpdateRefreshInterval})
		startUpdateRefresh(a.applicationConfig.Context, m.RefreshUpdates, addonUpdateRefreshEvery)
		// The staging area of zip files waits empty at start: a file that was
		// uploaded before a restart has to be uploaded again.
		files := &uploads.Store{Root: filepath.Join(c.Root, "uploads")}
		files.Purge()
		m.SetUploads(files)
		a.addonSources = cat.Sources
		m.SetApplyLibraries(func() error { return a.ApplyLibraries() })
		if err = m.Reconcile(a.applicationConfig.Context); err != nil {
			return err
		}
	}
	if c.InstanceID == c.OwnerID {
		// Before any command can run: what the file requires is refused from
		// the first one.
		m.SetRequired(preinstall.Required(seeds))
	}
	// Missing preinstalled add-ons are installed before any add-on process
	// starts, and before the refresh so it reads their libraries too.
	var seeding *preinstall.Run
	if c.InstanceID == c.OwnerID && len(seeds.Addons) > 0 {
		seeding = preinstall.Start(a.applicationConfig.Context, m, seeds)
	}
	if cat.Sources != nil {
		startLibraryRefresh(a.applicationConfig.Context, cat.Sources.RefreshEnabled)
	}
	if c.InstanceID == c.OwnerID {
		limits := contract.DefaultLimits()
		a.writeModelsProbe()
		a.addonHostOps = a.newAddonHostOps(m, limits)
		if err := a.registerAddonCredentialOps(a.addonHostOps.Broker); err != nil {
			return err
		}
		if err := a.registerAddonInstanceOps(a.addonHostOps.Broker); err != nil {
			return err
		}
		if err := a.registerAddonP2POps(a.addonHostOps.Broker); err != nil {
			return err
		}
		a.addonDataRoot = filepath.Join(c.Root, "data")
		supervisor, err := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(c.Root, "runtime"), DataRoot: filepath.Join(c.Root, "data"), Limits: limits, ReadyTimeout: limits.ReadTimeout, StableHealth: limits.BackoffMax, HostOps: a.addonHostOps, Preparation: a.addonHostSettings.PreparationHint, WSL: addonWSL(c.WSLDistro)})
		if err != nil {
			return err
		}
		a.addonHostDataDir = supervisor.HostDataDir
		if err = m.AttachRuntime(a.applicationConfig.Context, supervisor); err != nil {
			_ = supervisor.Close(context.Background())
			return err
		}
	}
	a.addonSources = cat.Sources
	if cat.Sources != nil {
		a.backendLibrary = &backendlib.Installer{
			Catalog: cat, SystemState: a.applicationConfig.SystemState, ModelLoader: a.modelLoader,
			MaxBytes: c.BackendMaxBytes, RequireIntegrity: a.applicationConfig.RequireBackendIntegrity,
			KeepPrevious: a.keepsPreviousHere,
		}
	}
	a.addonManager = m
	if c.InstanceID == c.OwnerID {
		go a.runAddonAutoUpgrade(a.applicationConfig.Context, upgradeInitialDelay, upgradeCheckInterval)
	}
	if err := a.registerHostShareKinds(); err != nil {
		return err
	}
	if err := a.startAddonGateway(); err != nil {
		return err
	}
	// Upgrades wait for the gateway: it gives data recovery the owner's access
	// policy, and a new version must start before it replaces the old one.
	if seeding != nil {
		m.SetPreinstallFailures(seeding.Finish(a.applicationConfig.Context))
	}
	started = true
	if closeSettings := a.addonHostSettingsClose; closeSettings != nil {
		go func() {
			select {
			case <-a.applicationConfig.Context.Done():
				closeSettings()
			case <-a.addonHostSettingsDone:
			}
		}()
	}
	return nil
}

// startLibraryRefresh fills the owner's library cache in the background. The
// refresh asks every enabled library over the network, up to 30 seconds in all,
// and an unreachable library must not keep LocalAI or the installed add-ons
// down. Until it ends the cache is empty, as it is after any failed refresh;
// an explicit refresh does the same work again.
// addonUpdateRefreshEvery is how often the owner asks the libraries about the
// installed add-ons in the background. The check is an observation; an upgrade
// decides again when it runs.
const addonUpdateRefreshEvery = 30 * time.Minute

// startUpdateRefresh checks the installed add-ons shortly after start and then
// on every interval, until ctx ends. Without it the answer of the update check
// is empty after each restart and the page shows "not known" until an
// administrator asks.
func startUpdateRefresh(ctx context.Context, refresh func(context.Context) int, every time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		// Let the startup read of the libraries finish first.
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			refresh(ctx)
			timer.Reset(every)
		}
	}()
}

func startLibraryRefresh(ctx context.Context, refresh func(context.Context) error) {
	go func() {
		if err := refresh(ctx); err != nil && ctx.Err() == nil {
			xlog.Warn("Could not refresh the add-on libraries at startup", "error", err)
		}
	}()
}

// libraryInstallNoProgress adapts the library installer to the assistant's
// installer interface, which does not report progress.
// The install runs under the guard of every library install of this node.
type libraryInstallNoProgress struct {
	in   *backendlib.Installer
	jobs func() *backendlib.JobRunner
	// gallery keeps the change log; the install itself has no operation.
	gallery func() *galleryop.GalleryService
}

func (l libraryInstallNoProgress) Install(ctx context.Context, sourceID, backend, version string) error {
	return l.gallery().RecordChange(galleryop.Change{
		Kind: galleryop.ChangeBackend, Action: galleryop.ActionInstall, Element: backend, Origin: galleryop.OriginFrom(ctx, galleryop.Origin{}),
	}, func() error {
		return l.jobs().Run(ctx, backendlib.Job{SourceID: sourceID, Backend: backend, Version: version})
	})
}

func (l libraryInstallNoProgress) Updates(ctx context.Context) ([]localaitools.BackendLibraryUpdate, error) {
	found, err := l.in.Updates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.BackendLibraryUpdate, 0, len(found))
	for _, u := range found {
		out = append(out, localaitools.BackendLibraryUpdate{
			Name: u.Name, SourceID: u.SourceID,
			InstalledVersion: u.InstalledVersion, InstalledDigest: u.InstalledDigest,
			Version: u.Version, Digest: u.Digest, Signed: u.Signed,
		})
	}
	return out, nil
}

// CloudAuth manages the shared upstream login of each opted-in model.
func (a *Application) CloudAuth() *modelauth.Service { return a.cloudAuth }
