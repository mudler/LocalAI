package worker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	cliContext "github.com/mudler/LocalAI/core/cli/context"
	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"

	"github.com/mudler/LocalAI/core/services/diskreclaim"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/model"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/LocalAI/pkg/signals"
	"github.com/mudler/LocalAI/pkg/splitenv"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

// Run starts the distributed backend worker: registers with the frontend,
// holds the routes its operator gave it (NATS, the tunnel, or both), and blocks
// on signals.
func Run(_ *cliContext.Context, cfg *Config) error {
	return run(context.Background(), cfg, ServeOptions{})
}

// Serve runs the worker inside a LocalAI server process, until ctx ends or
// the frontend asks the worker to stop. It returns ErrStoppedByFrontend in
// the second case, and the refusal of the frontend when the frontend refuses
// the registration (see RegistrationRefused).
//
// It is the code of Run with what a process owns left out, because the
// process belongs to the server: no signal handler, no change of the
// environment of the process (the data plane token and the addresses of
// model-split workers), and no change of the process-wide GPU selection
// budget or VRAM total. The backends directory is the one of the server, so
// the worker does not clean it at start, and it refuses to delete, upgrade or
// roll back a backend there: the server manages its own backends. It joins
// over a websocket tunnel only.
func Serve(ctx context.Context, cfg *Config, opts ServeOptions) error {
	opts.embedded = true
	return run(ctx, cfg, opts)
}

// ServeOptions changes how Serve runs.
type ServeOptions struct {
	// Status, when set, receives the phase of the worker each time it
	// changes, with the error that keeps it there (nil when there is none).
	Status func(Phase, error)

	embedded bool
}

// Phase is the state of a worker that Serve runs.
type Phase string

const (
	// PhaseRegistering: the worker registers with the frontend.
	PhaseRegistering Phase = "registering"
	// PhaseWaitingApproval: the frontend holds the node until an admin
	// approves it.
	PhaseWaitingApproval Phase = "waiting_approval"
	// PhaseConnected: at least one route to the frontend is connected.
	PhaseConnected Phase = "connected"
	// PhaseReconnecting: no route is connected, and the worker tries again.
	PhaseReconnecting Phase = "reconnecting"
	// PhaseStopping: the worker drains and leaves.
	PhaseStopping Phase = "stopping"
)

// ErrStoppedByFrontend is returned by Serve when the frontend asked the worker
// to stop (the node.stop verb).
var ErrStoppedByFrontend = errors.New("the other instance asked this machine to stop")

func (o ServeOptions) report(p Phase, err error) {
	if o.Status != nil {
		o.Status(p, err)
	}
}

func run(parent context.Context, cfg *Config, opts ServeOptions) error {
	xlog.Info("Starting worker", "advertise", cfg.advertiseAddr(), "basePort", cfg.effectiveBasePort(), "embedded", opts.embedded)
	cfg.embedded = opts.embedded
	if !opts.embedded {
		// Before any detection (system state, registration, heartbeats), so the
		// total the frontend sees is the operator's.
		xsysinfo.SetWorkerGPUSelectionBudget(cfg.VRAMBudget)
		defer xsysinfo.SetWorkerGPUSelectionBudget("")
		xsysinfo.ApplyVRAMTotalSetting(cfg.VRAMTotal)
	}
	if err := cfg.validateFrontend(); err != nil {
		return err
	}
	if opts.embedded && cfg.Join != "" {
		return errors.New("a worker inside a server joins over a websocket tunnel only, not with a P2P invite")
	}
	if opts.embedded {
		// The directory of the worker is its own, under the data path of the
		// server, and nothing else makes it. The file server refuses an
		// upload into a models directory that does not exist.
		if err := os.MkdirAll(cfg.ModelsPath, 0o750); err != nil {
			return fmt.Errorf("creating the models directory of the worker: %w", err)
		}
	}

	if err := cfg.validateReclaim(); err != nil {
		return err
	}

	// Fail fast (before prefetch/registration/NATS) when enforcement is on but the
	// worker has no token to register with: the worker's HTTP file-transfer server
	// fails open on an empty token (see nodes.checkBearerToken), so refuse to
	// start rather than register and then die mid-boot. A worker with a join token
	// gets its data plane token from the frontend, and is checked again below.
	if cfg.RegistrationAuthRequired() && cfg.RegistrationToken == "" && cfg.JoinToken == "" {
		return fmt.Errorf("registration auth is required (LOCALAI_REGISTRATION_REQUIRE_AUTH or LOCALAI_DISTRIBUTED_REQUIRE_AUTH) but neither LOCALAI_REGISTRATION_TOKEN nor LOCALAI_JOIN_TOKEN is set — refusing to start an unauthenticated file-transfer server")
	}

	systemState, err := cfg.systemState()
	if err != nil {
		return fmt.Errorf("getting system state: %w", err)
	}

	ml := model.NewModelLoader(systemState)
	ml.SetBackendLoggingEnabled(true)
	cfg.openBackendLogs(ml.BackendLogs())
	defer ml.BackendLogs().Close()

	if opts.embedded {
		// The server swept the directory at its own start, and an install of
		// the server may run now: a sweep would take its files.
		if err := gallery.RegisterBackends(systemState, ml); err != nil {
			return fmt.Errorf("registering installed backends: %w", err)
		}
	} else if err := registerInstalledBackends(systemState, ml); err != nil {
		return err
	}

	// Parse galleries config
	var galleries []config.Gallery
	if err := json.Unmarshal([]byte(cfg.BackendGalleries), &galleries); err != nil {
		xlog.Warn("Failed to parse backend galleries", "error", err)
	}

	// Prefetch gallery models over the worker's outbound internet before we
	// start accepting backend.install events. Non-fatal on every failure path:
	// if the gallery is unreachable, an ID is unknown, or LOCALAI_GALLERIES is
	// malformed, the worker still starts and the master can push files on
	// demand (existing fallback behaviour). Placed BEFORE registration so a
	// large download doesn't delay heartbeat — registration happens after.
	// Actually: keep it before registration so a worker that's still warming
	// the cache isn't yet announced as ready. The fast no-op path on a hot
	// PVC keeps restarts cheap.
	prefetchModels(context.Background(), cfg, systemState, ml, galleries, nil)

	// A worker with an invite joins over P2P: it redeems the invite (once),
	// and every call to the frontend goes over the P2P layer from here on.
	if cfg.Join != "" {
		// A signal during the redeem or the wait for a hole punch ends it,
		// so the worker does not have to wait out the join timeout to stop.
		joinCtx, stopJoin := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		join, err := joinP2P(joinCtx, cfg)
		stopJoin()
		if err != nil {
			return err
		}
		defer func() { _ = join.Close() }()
		cfg.join = join
		cfg.RegisterTo = join.FrontendURL()
	}

	// The routes this worker holds: the choice of its operator, read from its
	// flags. The frontend says nothing about them.
	routes, err := cfg.routes()
	if err != nil {
		return err
	}
	holdsNATS := slices.Contains(routes, RouteNATS)

	// Self-registration with frontend (with retry)
	regClient := &workerregistry.RegistrationClient{
		FrontendURL:       cfg.RegisterTo,
		RegistrationToken: cfg.RegistrationToken,
		JoinToken:         cfg.JoinToken,
	}
	if cfg.join == nil {
		// The own credential of the node lives in the state directory, so that a
		// restart registers with it and needs no join token.
		regClient.Credential = &workerregistry.FileCredential{
			Dir: cfg.dataDir(), FrontendURL: cfg.RegisterTo, NodeName: cfg.nodeName(),
		}
	}
	if cfg.join != nil {
		// Longer than over TCP: the first call may wait for a hole punch.
		regClient.HTTPClient = cfg.join.HTTPClient(p2pCallTimeout)
	}

	// Context cancelled on shutdown — used by registration waits, heartbeat, and
	// other background goroutines.
	shutdownCtx, shutdownCancel := context.WithCancel(parent)
	defer shutdownCancel()

	// The disk tier of the prompt cache. This worker owns its files: they
	// live under its own data dir, its backends write them and its own
	// janitor keeps them in bounds. The settings and the purges come from
	// the frontends over the control verbs (promptcache.sync); until the
	// first sync the worker runs the defaults. Its own switch can only turn
	// the tier off.
	promptCache := promptcachesvc.NewWorker(!cfg.PromptCacheDisk, workerIncarnation)
	promptCacheRoot, promptCacheSource := cfg.promptCacheRoot(pc.OSStats{})
	if promptCacheRoot == "" {
		xlog.Warn("The disk prompt cache is off on this worker: it has no local directory for it. Set --data-path, or --prompt-cache-path or LOCALAI_PROMPT_CACHE_PATH, to a directory on a local disk",
			"models_path", cfg.ModelsPath)
	} else {
		xlog.Debug("prompt cache root", "path", promptCacheRoot, "from", promptCacheSource)
	}
	promptCacheNode := promptcachesvc.NewNode(promptCacheRoot, cfg.ModelsPath, promptCache.Settings,
		promptcachesvc.WithUsers(promptCache.Users))
	promptCacheNode.CheckRoot()
	// Tiers of the disk space reclaimer that a worker owns: abandoned partial
	// downloads and previous builds of backends. The staged models tier is
	// added below, once the record of staged models exists.
	promptCacheNode.AddReclaimSources(
		&diskreclaim.StagingSource{ModelsPath: cfg.ModelsPath, StagingPath: systemState.StagingPath},
		&diskreclaim.BackendsSource{BackendsPath: cfg.BackendsPath},
	)
	promptCache.Attach(promptCacheNode)
	cacheCopier := newPromptCacheCopier(promptCacheNode, promptCache, regClient, cfg.linkInfo)
	ml.SetBackendEnv(promptCacheNode.BackendEnv)
	promptCacheNode.Start(shutdownCtx)

	// Backends of a worker on NATS listen on every interface, and the frontends
	// dial the address it registered. Such a worker can be dialled whether or not
	// the operator gave it an address. A worker that holds only a tunnel and has
	// no address says that nothing can dial it, and the frontend drops its
	// address.
	baseBody := cfg.registrationBody()
	baseBody["routable"] = cfg.hasRoutableAddress() || holdsNATS
	registrationBody := func() map[string]any {
		b := make(map[string]any, len(baseBody)+1)
		maps.Copy(b, baseBody)
		return b
	}
	natsLocal := NATSLocal{
		URL: cfg.NatsURL, JWT: cfg.NatsJWT, Seed: cfg.NatsUserSeed, Required: cfg.NatsAuthRequired(),
		TLS: messaging.TLSFiles{CA: cfg.NatsTLSCA, Cert: cfg.NatsTLSCert, Key: cfg.NatsTLSKey},
	}

	// Register once for the identity of the node, with no credential. Each route
	// then gets its own credential from a registration that asks for that route
	// only (see the route holder below), so that a route that waits, for an
	// approval or for a frontend, holds back no other route, and so that the
	// refresh of the NATS credential never mints a new tunnel token.
	opts.report(PhaseRegistering, nil)
	identityRegister := registerFor(regClient, registrationBody)
	// A frontend that refuses the worker (a spent join token, a loop) refuses
	// it again on every try. The CLI worker keeps trying, as it always did; a
	// worker inside a server stops and says why.
	var refused error
	if opts.embedded {
		inner := identityRegister
		identityRegister = func(ctx context.Context) (*workerregistry.RegisterResponse, error) {
			res, err := inner(ctx)
			if err != nil {
				var r *workerregistry.RegistrationRefused
				if errors.As(err, &r) && r.Permanent() {
					refused = r
					shutdownCancel()
				}
				opts.report(PhaseRegistering, err)
			}
			return res, err
		}
	}
	idMgr := workerregistry.NewCredentialManager(identityRegister, false)
	res, regErr := idMgr.Acquire(shutdownCtx)
	if refused != nil {
		return refused
	}
	if regErr != nil {
		if parent.Err() != nil {
			return nil
		}
		return fmt.Errorf("failed to register with frontend: %w", regErr)
	}
	nodeID := res.ID
	xlog.Info("Registered with frontend", "nodeID", nodeID, "frontend", cfg.RegisterTo, "routes", routes)
	if res.Status == "pending" {
		opts.report(PhaseWaitingApproval, nil)
	}
	// The data plane token guards the file server and the backends of this
	// worker, and each of them reads it once, when it starts. A frontend gives
	// it to an approved node only, so a node that waits for approval waits
	// here: nothing of the worker listens before it has the token.
	tokenCtx, stopTokenWait := shutdownCtx, context.CancelFunc(func() {})
	if !opts.embedded {
		tokenCtx, stopTokenWait = signal.NotifyContext(shutdownCtx, os.Interrupt, syscall.SIGTERM)
	}
	cfg.dataToken, err = regClient.AwaitWorkerToken(tokenCtx, registerFor(regClient, registrationBody),
		workerctl.WorkerAuthToken(cfg.RegistrationToken), workerregistry.WorkerTokenWait{})
	stopTokenWait()
	if err != nil {
		xlog.Info("Stopped while the node waited for approval", "nodeID", nodeID)
		return nil
	}
	if cfg.RegistrationAuthRequired() && cfg.dataToken == "" {
		return fmt.Errorf("registration auth is required but the frontend gave this worker no data plane token: set a registration token on the frontend — refusing to start an unauthenticated file-transfer server")
	}
	heartbeatInterval, err := time.ParseDuration(cfg.HeartbeatInterval)
	if err != nil && cfg.HeartbeatInterval != "" {
		xlog.Warn("invalid heartbeat interval, using default 10s", "input", cfg.HeartbeatInterval, "error", err)
	}
	heartbeatInterval = cmp.Or(heartbeatInterval, 10*time.Second)

	// Start HTTP file transfer server. (Empty-token enforcement is handled at
	// the top of Run so the worker fails before registering.)
	bindHost := cfg.bindHost(holdsNATS)
	httpAddr := cfg.resolveHTTPAddr(bindHost)
	stagingDir := filepath.Join(cfg.ModelsPath, "..", "staging")
	cacheDir := filepath.Join(cfg.ModelsPath, "..", "cache")
	dataDir := cfg.dataDir()
	ephemeralRoots := []string{
		filepath.Join(stagingDir, "ephemeral"),
		filepath.Join(cacheDir, "ephemeral"),
	}
	byteLimit, minFreeBytes, err := effectiveEphemeralCapacity(
		ephemeralRoots,
		cfg.EphemeralStagingByteLimit,
		cfg.EphemeralStagingMinFreeBytes,
	)
	if err != nil {
		return fmt.Errorf("resolving ephemeral staging capacity: %w", err)
	}
	ephemeralCapacity, err := NewEphemeralCapacityGuard(ephemeralRoots, byteLimit, minFreeBytes)
	if err != nil {
		return fmt.Errorf("initializing ephemeral staging capacity: %w", err)
	}
	xlog.Info("Ephemeral staging capacity configured", "roots", ephemeralRoots, "byteLimit", byteLimit, "minFreeBytes", minFreeBytes)
	StartEphemeralRootsCleanup(shutdownCtx, ephemeralRoots, ephemeralCapacity, 0, 0)
	// Output files of finished requests: the HTTP carrier allocates them in
	// the staging directory, the object storage carrier in the cache.
	// With storage reclaim of the staging category on, the sweep takes the
	// time to live of that category, so the two agree.
	outputDirs := []string{stagingDir, outputTempDir(cacheDir)}
	reclaimControl := cfg.newWorkerReclaim(nodeID)
	startOutputTempCleanup(shutdownCtx, outputDirs, reclaimControl.sweepTTL, 0)
	// The readiness gate is created here but only armed once the routes are held
	// and the backend supervisor exists, below, because the gate probes both.
	// Until then /readyz reports ready, which is correct: reaching this line
	// means the worker has already registered with the frontend, so it is
	// mid-startup rather than broken.
	readiness := &nodes.WorkerReadiness{}
	// The models the frontends stage to this worker, and their storage
	// reclaim. The supervisor that knows which models run comes later; until
	// then every model counts as running.
	var running atomic.Pointer[backendSupervisor]
	stagedModels, err := cfg.newStagedModels(nodeID,
		reclaimControl.applying(func(ctx context.Context, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
			return regClient.StagedModels(ctx, nodeID, q)
		}),
		func(model string) bool {
			s := running.Load()
			return s == nil || s.holdsModel(model)
		})
	if err != nil {
		return fmt.Errorf("initializing the record of staged models: %w", err)
	}
	reclaimControl.attach(stagedModels, outputDirs)
	// The staged copies of models are the last tier of the disk space
	// reclaimer. The store deletes only files this worker received and the
	// frontend can send again, and nothing in a directory that may be shared.
	promptCacheNode.AddReclaimSources(&diskreclaim.StagedModelsSource{
		Collector: stagedModels,
		Enabled:   func() bool { return stagedModels.Settings().Enabled },
	})
	stopReclaim := reclaimControl.start(shutdownCtx)
	defer stopReclaim()
	// The control verbs are served over HTTP on this server when the worker holds
	// a tunnel, because the tunnel reaches it with the http stream tag. The
	// control plane is a slot on the server, empty until the tunnel is attached.
	// While it is empty the path answers as a path that does not exist. A worker
	// that has no frontend URL a tunnel can use mounts no plane at all.
	plane := NewBackendPlane(cfg, nodeID, httpAddr, natsLocal)
	if slices.Contains(routes, RouteTunnel) && !plane.CanTunnel() {
		_, terr := tunnelEndpoint(cfg.RegisterTo, nodeID)
		return terr
	}
	controlMux := plane.Control()
	httpServer, err := nodes.StartFileTransferServerWithStagedModels(httpAddr, stagingDir, cfg.ModelsPath, dataDir, cfg.dataToken, config.DefaultMaxUploadSize, readiness, ephemeralCapacity, controlMux, stagedModels, ml.BackendLogs())
	if err != nil {
		return fmt.Errorf("starting HTTP file transfer server: %w", err)
	}

	// Process supervisor — manages multiple backend gRPC processes on different ports
	basePort := cfg.effectiveBasePort()
	// Buffered so NATS stop handler can send without blocking
	sigCh := make(chan os.Signal, 1)
	// stopByServer closes when the server that runs this worker stops it, as
	// opposed to a stop of the frontend over the node.stop verb.
	stopByServer := make(chan struct{})
	if opts.embedded {
		go func() {
			select {
			case <-parent.Done():
				close(stopByServer)
				select {
				case sigCh <- syscall.SIGTERM:
				default:
				}
			case <-shutdownCtx.Done():
			}
		}()
	} else {
		// NotifyTermination also covers a stop request from the Windows service
		// manager, which is not a signal.
		signals.NotifyTermination(sigCh)
		served := make(chan struct{})
		defer close(served)
		holdTermination(cfg, served)
	}

	// Set the data plane token once before any backends are started
	if cfg.dataToken != "" {
		if opts.embedded {
			// The environment of the process is the server's, and its own
			// backends must not take this token: the backends of this worker
			// get it in their own environment.
			token := cfg.dataToken
			ml.SetBackendEnv(func() map[string]string {
				env := maps.Clone(promptCacheNode.BackendEnv())
				if env == nil {
					env = map[string]string{}
				}
				env[grpc.AuthTokenEnvVar] = token
				return env
			})
		} else if err := os.Setenv(grpc.AuthTokenEnvVar, cfg.dataToken); err != nil {
			nodes.ShutdownFileTransferServer(httpServer)
			return fmt.Errorf("setting backend authentication token: %w", err)
		}
	}

	supervisor := &backendSupervisor{
		cfg:          cfg,
		ml:           ml,
		systemState:  systemState,
		galleries:    galleries,
		nodeID:       nodeID,
		sigCh:        sigCh,
		processes:    make(map[string]*backendProcess),
		portAffinity: make(map[string]portOwnership),
		nextPort:     basePort,
		minPort:      basePort,
		maxPort:      cfg.effectiveMaxPort(basePort),
		bindHost:     bindHost,
	}

	running.Store(supervisor)

	// registerVerbs claims every verb of the worker on a control server: the
	// NATS one, or the HTTP one behind the tunnel. It is called for each route
	// the worker attaches.
	var registerVerbs func(control controlServer) error

	// The routes of the worker. Each is attached on its own and attached again
	// when it fails, and the heartbeat reports which of them the worker holds.
	staticNATS := cfg.NatsJWT != "" || cfg.NatsUserSeed != ""
	held := NewRouteHolder(RouteHolderOptions{
		Routes:    routes,
		Attachers: plane.Attachers(),
		Credentials: func(r Route) *workerregistry.CredentialManager {
			return workerregistry.NewCredentialManagerFor(
				registerFor(regClient, registrationBody, r), r == RouteNATS && cfg.NatsAuthRequired() && !staticNATS, string(r))
		},
		Heartbeat: newRunReporter(ml.BackendLogs()).wrap(func(ctx context.Context, body map[string]any) error {
			return regClient.SendHeartbeat(ctx, nodeID, body)
		}),
		Body: func() map[string]any {
			body := cfg.heartbeatBody()
			// Also when 0: an override can switch the category off.
			body["reclaimable_disk"] = stagedModels.Reclaimable()
			return body
		},
		Interval: heartbeatInterval,
	})
	defer held.Close()

	// Arm the readiness gate now that the worker can actually receive work. A
	// worker that is up but cut off from every route reports 503 instead of a
	// meaningless 200 (#10987).
	//
	// Readiness also covers the data path: a worker whose link is fine but whose
	// backend processes have died is up and useless, and the scheduler cannot
	// tell the difference from the link alone.
	readiness.Set(nodes.CompositeReadiness(
		held.Ready,
		nodes.BackendDataPathReadiness(supervisor, func(addr string) error {
			conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				return err
			}
			return conn.Close()
		}),
	))

	// A previous worker that was killed left its backends running. Kill them
	// now, before this worker hands out ports or reports an incarnation.
	supervisor.ledger = newProcessLedger(filepath.Join(dataDir, "worker-processes.json"))
	if n := supervisor.ledger.sweepStale(); n > 0 {
		xlog.Warn("Killed backend process groups left behind by a previous worker", "count", n)
	}

	// The watchdog stops load operations the controller no longer renews.
	go supervisor.runOperationWatchdog(shutdownCtx)
	go supervisor.runOperationProgress(shutdownCtx)

	// One prefetcher for every control server, so its requests run one at a
	// time whichever route delivers them.
	prefetcher := newModelPrefetcher(cfg)
	registerVerbs = func(control controlServer) error {
		if err := supervisor.registerLifecycleVerbs(control); err != nil {
			return fmt.Errorf("serving the worker lifecycle verbs: %w", err)
		}
		if err := prefetcher.register(control); err != nil {
			return fmt.Errorf("serving model.prefetch: %w", err)
		}
		if err := registerPromptCacheVerbs(control, promptCache); err != nil {
			return fmt.Errorf("serving the prompt cache verbs: %w", err)
		}
		if err := registerPromptCachePull(control, cacheCopier); err != nil {
			return fmt.Errorf("serving promptcache.pull: %w", err)
		}
		if err := registerReclaimVerbs(control, reclaimControl); err != nil {
			return fmt.Errorf("serving the storage reclaim verbs: %w", err)
		}
		// Serve the file staging verbs only when S3 is configured
		if cfg.StorageURL != "" {
			if err := cfg.registerFileStagingVerbs(control, ephemeralCapacity, stagedModels); err != nil {
				return fmt.Errorf("serving the file staging verbs: %w", err)
			}
		}
		return nil
	}
	plane.setServe(registerVerbs)

	// The cluster copy of the disk prompt cache: it uploads nothing before the
	// first sync, and nothing at all while the cluster keeps it off.
	cacheCopier.start(shutdownCtx, nodeID)

	// Hold every route from here on. A route that cannot be attached now is
	// tried again in the background, and the worker serves on the others.
	go held.Run(shutdownCtx)

	// Model-split workers attached to this node: the backends it starts read
	// their addresses from the environment, as on a standalone server. A
	// worker inside a server has no split: the environment is the server's,
	// and its own backends would read the addresses too.
	splitDone := make(chan struct{})
	if opts.embedded {
		close(splitDone)
	} else {
		split := newSplitNode(splitConfig{
			Sync: func(ctx context.Context, rep workerctl.SplitReport) (*workerctl.SplitAssignment, error) {
				return regClient.SplitSync(ctx, nodeID, rep)
			},
			Interval: heartbeatInterval,
			Join:     cfg.join,
			NewHost:  cfg.splitHost,
			OnLlama: func(addrs []string) {
				if err := splitenv.SetLlama(addrs); err != nil {
					xlog.Error("Could not set the llama.cpp RPC servers", "error", err)
				}
			},
			OnMLX: func(hostfile []string) {
				if err := splitenv.SetMLX(dataDir, hostfile); err != nil {
					xlog.Error("Could not write the MLX hostfile", "error", err)
				}
			},
		})
		go func() {
			defer close(splitDone)
			split.run(shutdownCtx)
		}()
	}

	if opts.Status != nil {
		go reportRoutes(shutdownCtx, held, opts)
	}

	xlog.Info("Worker ready, waiting for backend.install events")
	<-sigCh
	ml.NoteShutdown()

	xlog.Info("Shutting down worker")
	opts.report(PhaseStopping, nil)
	// Refuse new loads and abort the running ones first, while the routes
	// still carry the frontend's stops: a load that the frontend is waiting
	// for is then released in seconds, not after its stop window.
	supervisor.beginShutdown()
	abortWait := parseShutdownWindow("LOCALAI_SHUTDOWN_ABORT_WAIT", cfg.ShutdownAbortWait, defaultShutdownAbortWait)
	aborted, loadsEnded := supervisor.abortLoadOperations(abortWait)
	if len(aborted) > 0 {
		xlog.Info("Aborted the loads in progress", "count", len(aborted))
	}
	if !loadsEnded {
		// Telling the frontend the loads ended would let it place a model
		// again while a process of this worker may still load it.
		xlog.Warn("Not every load ended in the abort wait; the frontend releases them after their stop window", "abort_wait", abortWait)
	}
	shutdownCancel() // stop heartbeat loop immediately
	<-splitDone
	regClient.GracefulShutdown(nodeID, workerregistry.ShutdownOptions{
		LoadsEnded:  loadsEnded,
		RequestWait: parseShutdownWindow("LOCALAI_SHUTDOWN_REQUEST_WAIT", cfg.ShutdownRequestWait, workerregistry.DefaultShutdownRequestWait),
		Timeout:     parseShutdownWindow("LOCALAI_SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout, workerregistry.DefaultShutdownTimeout),
	})
	stopAndFlush(
		func() { supervisor.stopAllBackends(false, model.StopShutdown) },
		cacheCopier,
		parseShutdownWindow("LOCALAI_SHUTDOWN_CACHE_FLUSH_WAIT", cfg.ShutdownCacheFlushWait, defaultShutdownCacheFlushWait),
		func() { nodes.ShutdownFileTransferServer(httpServer) },
	)
	if opts.embedded {
		select {
		case <-stopByServer:
		default:
			return ErrStoppedByFrontend
		}
	}
	return nil
}

// reportRoutes tells the status callback whether a route to the frontend is
// connected, each time that changes.
func reportRoutes(ctx context.Context, held *RouteHolder, opts ServeOptions) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var last Phase
	var lastErr string
	for {
		phase, err := PhaseConnected, held.Ready()
		if err != nil {
			phase = PhaseReconnecting
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if phase != last || msg != lastErr {
			last, lastErr = phase, msg
			opts.report(phase, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// registerInstalledBackends cleans what a crash in the middle of a backend
// install or upgrade left in the backends directory, then registers the
// installed backends. The worker calls it before it subscribes to install
// events or serves its control routes, so no install of this process can
// run at the same time as the sweep. The sweep is best-effort: it logs what
// it cannot clean and never fails the start.
func registerInstalledBackends(systemState *system.SystemState, ml *model.ModelLoader) error {
	if removed, restored := gallery.SweepSwapLeftovers(systemState); len(removed) > 0 || len(restored) > 0 {
		xlog.Info("Cleaned the backends directory after an interrupted update", "removed", removed, "restored", restored)
	}
	if err := gallery.RegisterBackends(systemState, ml); err != nil {
		return fmt.Errorf("registering installed backends: %w", err)
	}
	return nil
}

func (cfg *Config) systemState() (*system.SystemState, error) {
	return system.GetSystemState(
		system.WithModelPath(cfg.ModelsPath),
		system.WithBackendPath(cfg.BackendsPath),
		system.WithBackendSystemPath(cfg.BackendsSystemPath),
		system.WithRequireBackendIntegrity(cfg.RequireBackendIntegrity),
		system.WithPreferDevelopmentBackends(cfg.PreferDevelopmentBackends),
		system.WithDisableBackendInstall(cfg.DisableBackendInstall),
	)
}
