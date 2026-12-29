package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/tunnel"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

const (
	// workerPoolDBFile is the registry of a worker pool: the nodes, their
	// models, the load jobs, the join tokens and the cluster settings.
	workerPoolDBFile = "workers.db"
	// workerPoolSecretFile holds the secret of a worker pool. Only this
	// process reads it.
	workerPoolSecretFile = "worker-pool-secret"
)

// WorkerPool holds the services of a single-machine instance that accepts
// workers (--accept-workers).
//
// It is not distributed mode. The application stays single-machine:
// Application.Distributed() is nil, so backends and models install on this
// machine and chats, jobs and the rest keep their local form. The pool adds
// only what reaches a worker: the registry, the join tokens, the tunnel and
// its route, the router, the health monitor and the reconciler.
//
// It runs on a SQLite file and one frontend. Workers hold a tunnel to this
// process, so there is no NATS server and no other listener. The broadcasts
// that the services send stay in the process (carrier.LocalBus), and the
// record of who holds a tunnel is in memory (cluster.LocalOwnership).
type WorkerPool struct {
	Registry *nodes.NodeRegistry
	// JoinTokens holds the join tokens that the operator makes for workers.
	JoinTokens *cluster.JoinTokenStore
	// JoinLimiter throttles the callers that present a join token that is not
	// valid.
	JoinLimiter *cluster.JoinFailureLimiter
	// Settings holds the cluster settings that the join tokens and the router
	// read (join_auto_approve, the carrier weights).
	Settings *cluster.SettingsStore
	// Tunnels holds the sessions that workers opened to this process.
	Tunnels *tunnel.Registry
	// Ownership records which tunnels are held, in memory.
	Ownership   *cluster.LocalOwnership
	Broadcaster messaging.Broadcaster
	Router      *nodes.SmartRouter
	Health      *nodes.HealthMonitor
	Reconciler  *nodes.ReplicaReconciler
	FileMgr     *storage.FileManager
	// ModelAdapter is the router as the model loader takes it.
	ModelAdapter *nodes.ModelRouterAdapter
	Unloader     nodes.NodeControl
	ModelCleanup *nodes.ModelCleanupService
	// Clients builds the gRPC client for a backend of a worker, through its
	// tunnel.
	Clients nodes.BackendClientFactory
	// WorkerHTTPDial reaches the HTTP server of a worker for the backend logs.
	WorkerHTTPDial nodes.WorkerNetDialerFor

	db           *gorm.DB
	store        storage.ObjectStore
	bus          *carrier.Broadcaster
	routes       *carrier.RouteTable
	tunnelRoutes *carrier.WorkerRoute
	shutdownOnce sync.Once
}

// Disconnect ends the tunnel that this process holds for a node and drops what
// the routes cache for it. It reports whether a tunnel was held.
func (p *WorkerPool) Disconnect(nodeID string) bool {
	held := p.Tunnels.Disconnect(nodeID)
	p.routes.Forget(nodeID)
	return held
}

// Shutdown stops the services of the pool. It is safe on a nil receiver and
// runs once.
func (p *WorkerPool) Shutdown() {
	if p == nil {
		return
	}
	p.shutdownOnce.Do(func() {
		p.Tunnels.Close()
		p.Health.Stop()
		if closer, ok := p.store.(io.Closer); ok {
			_ = closer.Close()
		}
		p.bus.Close()
		if p.tunnelRoutes != nil && p.tunnelRoutes.Close != nil {
			p.tunnelRoutes.Close()
		}
		if sqlDB, err := p.db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		xlog.Info("Worker pool shut down")
	})
}

// Start runs the background work of the pool until ctx ends.
func (p *WorkerPool) Start(ctx context.Context) {
	p.Health.Start(ctx)
	go p.Reconciler.Run(ctx)
	go p.ModelCleanup.Run(ctx)
	storage.StartEphemeralCleanup(ctx, p.FileMgr, 0, 0)
}

// workerPoolSecret returns the secret of the pool: the registration token that
// the operator set, or one that is made at the first start and kept in a file
// that only this user reads.
//
// The data plane token is derived from it (workerctl.WorkerAuthToken), so the
// gRPC of a backend and the file routes of a worker are never open, and a
// registration that shows neither a join token nor this secret is refused. A
// pool has no state in which a worker serves without a secret.
func workerPoolSecret(cfg *config.ApplicationConfig) (string, error) {
	if cfg.Distributed.RegistrationToken != "" {
		return cfg.Distributed.RegistrationToken, nil
	}
	path := filepath.Join(cfg.DataPath, workerPoolSecretFile)
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		secret := strings.TrimSpace(string(raw))
		// 32 bytes in hex. A shorter file is a truncated or hand-made one, and
		// a weak secret must not open the data plane.
		if len(secret) < 64 {
			return "", fmt.Errorf("the secret of the worker pool in %s is too short; delete the file to make a new one (workers then join again)", path)
		}
		if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
			xlog.Warn("The secret of the worker pool is readable by other users of this machine; restrict the file to its owner", "path", path, "mode", info.Mode().Perm())
		}
		return secret, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("reading the secret of the worker pool: %w", err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("making the secret of the worker pool: %w", err)
	}
	secret := hex.EncodeToString(buf)
	if err := os.MkdirAll(cfg.DataPath, 0o750); err != nil {
		return "", fmt.Errorf("creating the data path for the worker pool: %w", err)
	}
	// O_EXCL: a file that appeared meanwhile is another process on the same
	// data path, and two processes must not run one pool.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("storing the secret of the worker pool: %w", err)
	}
	if _, err := f.WriteString(secret + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("storing the secret of the worker pool: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("storing the secret of the worker pool: %w", err)
	}
	xlog.Info("Made the secret of the worker pool", "path", path)
	return secret, nil
}

// initWorkerPool builds the worker pool of a single-machine instance. It
// returns nil when the pool is off: then nothing here runs, no file is created
// and no route gets a service. In auto mode the caller decides when to build:
// the call itself is the first thing that creates a file.
//
// It sets the registration token of the configuration to the secret of the
// pool, so that everything that derives the data plane token reads one value.
func initWorkerPool(cfg *config.ApplicationConfig, configLoader *config.ModelConfigLoader, pinned nodes.PinnedModelResolver) (*WorkerPool, error) {
	if !cfg.AcceptWorkers && !cfg.AcceptWorkersAuto {
		return nil, nil
	}
	if err := cfg.ValidateWorkerPool(); err != nil {
		return nil, err
	}
	ctx := cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}

	secret, err := workerPoolSecret(cfg)
	if err != nil {
		return nil, err
	}
	cfg.Distributed.RegistrationToken = secret
	dataPlaneToken := cfg.Distributed.WorkerAuthToken()

	if err := os.MkdirAll(cfg.DataPath, 0o750); err != nil {
		return nil, fmt.Errorf("creating the data path for the worker pool: %w", err)
	}
	db, err := auth.OpenSQLiteFile(filepath.Join(cfg.DataPath, workerPoolDBFile))
	if err != nil {
		return nil, fmt.Errorf("opening the registry of the worker pool: %w", err)
	}
	success := false
	defer func() {
		if success {
			return
		}
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()

	settingsStore, err := cluster.NewSettingsStore(db)
	if err != nil {
		return nil, fmt.Errorf("initializing the settings of the worker pool: %w", err)
	}
	joinTokens, err := cluster.NewJoinTokenStore(db)
	if err != nil {
		return nil, err
	}
	if err := joinTokens.Purge(ctx); err != nil {
		xlog.Warn("Could not remove the old join tokens", "error", err)
	}

	registry, err := nodes.NewNodeRegistry(db)
	if err != nil {
		return nil, fmt.Errorf("initializing the node registry of the worker pool: %w", err)
	}
	registry.CountThisMachine(hosttelemetry.Local())
	registry.SetHeartbeatCheckpoint(cfg.Distributed.NodeHeartbeatCheckpointOrDefault())
	registry.SetDrainTimeout(cfg.Distributed.DrainTimeoutOrDefault())
	if configLoader != nil {
		registry.SetAliasResolver(configLoader)
	}

	// Files that a request stages for a worker go through the filesystem
	// store. A pool has no object storage: model files go to a worker over the
	// bulk lane of its tunnel.
	store, err := storage.NewFilesystemStore(filepath.Join(cfg.DataPath, "objectstore"))
	if err != nil {
		return nil, fmt.Errorf("initializing the file store of the worker pool: %w", err)
	}
	fileMgr, err := storage.NewFileManager(store, filepath.Join(cfg.DataPath, "cache"))
	if err != nil {
		return nil, fmt.Errorf("initializing the file manager of the worker pool: %w", err)
	}

	// One frontend holds every tunnel, so the record of who holds one is in
	// memory and no peer link exists. The dialer has no relay: a worker whose
	// tunnel is not held here has no route.
	instanceID := uuid.NewString()
	ownership := cluster.NewLocalOwnership()
	tunnels := tunnel.NewRegistryOn(ownership, instanceID)
	dialer := tunnel.NewWorkerDialer(tunnels, nil)
	tunnelRoutes, err := carrier.NewTunnelRoutes(carrier.TunnelOptions{
		Dialer:         dialer,
		AgentSelector:  nodes.NewAgentSelector(registry, ownership, instanceID),
		Registry:       registry,
		InstallTimeout: cfg.Distributed.BackendInstallTimeoutOrDefault(),
		UpgradeTimeout: cfg.Distributed.BackendUpgradeTimeoutOrDefault(),
		KeepPrevious:   func() bool { return cfg.KeepPreviousVersions },
		Token:          dataPlaneToken,
		FileManager:    fileMgr,
		ExpectedSHA256: managedFileSHA256(cfg),
	})
	if err != nil {
		return nil, fmt.Errorf("building the routes of the tunnel: %w", err)
	}
	defer func() {
		if !success && tunnelRoutes.Close != nil {
			tunnelRoutes.Close()
		}
	}()
	routes := carrier.NewRouteTable(func(ctx context.Context, nodeID string) ([]nodes.Route, error) {
		n, err := registry.Get(ctx, nodeID)
		if err != nil {
			return nil, err
		}
		return nodes.RoutesOf(n), nil
	})
	routes.Pin(tunnelRoutes)

	// The broadcasts of the services (staging progress, worker telemetry) have
	// no other process to reach.
	broadcaster, err := carrier.NewBroadcaster(carrier.BroadcasterOptions{Floor: carrier.NewLocalBus().Bus()})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !success {
			broadcaster.Close()
		}
	}()

	clientFactory := carrier.NewClients(routes)
	fileStager := carrier.NewFiles(routes)
	remoteUnloader := carrier.NewCommands(routes)

	var galleriesJSON string
	if raw, err := json.Marshal(cfg.BackendGalleries); err == nil {
		galleriesJSON = string(raw)
	}

	healthMon := nodes.NewHealthMonitor(registry, db,
		cfg.Distributed.HealthCheckIntervalOrDefault(),
		cfg.Distributed.StaleNodeThresholdOrDefault(),
		dataPlaneToken,
		!cfg.Distributed.DisablePerModelHealthCheck,
		clientFactory,
	)
	healthMon.UsePresence(ownership, cluster.DefaultReconnectGrace)

	var (
		conflictResolver    nodes.ConcurrencyConflictResolver
		pinnedResolver      nodes.PinnedModelResolver
		modelFiles          func(string) []string
		finalizeLoad        func(context.Context, string, *pb.ModelOptions) error
		modelLoadTimeoutFor func(string) time.Duration
	)
	if configLoader != nil {
		finalizeLoad = backend.LoadOptionsFinalizer(configLoader)
		modelLoadTimeoutFor = func(modelID string) time.Duration {
			mc, ok := configLoader.GetModelConfig(modelID)
			if !ok {
				return 0
			}
			return mc.LoadTimeoutDuration()
		}
		conflictResolver = configLoader
		pinnedResolver = configLoader
		if cfg.SystemState != nil {
			modelFiles = declaredModelFiles(configLoader, cfg.SystemState.Model.ModelsPath)
		}
	}
	if pinned != nil {
		pinnedResolver = pinned
	}

	modelCleanup := nodes.NewModelCleanupService(registry, remoteUnloader)
	workerHTTPDial := carrier.NewRoutedWorkerDialer(routes)
	router := nodes.NewSmartRouter(registry, nodes.SmartRouterOptions{
		Unloader:              remoteUnloader,
		ModelCleanup:          modelCleanup,
		FileStager:            fileStager,
		InputRoots:            stagedInputRoots(cfg),
		ClientFactory:         clientFactory,
		GalleriesJSON:         galleriesJSON,
		AuthToken:             dataPlaneToken,
		DB:                    db,
		ConflictResolver:      conflictResolver,
		PinnedResolver:        pinnedResolver,
		ModelFiles:            modelFiles,
		OutputHider:           nodes.NewOutputHider(workerHTTPDial, dataPlaneToken),
		SharedModels:          cfg.Distributed.SharedModels,
		CarrierWeights:        settingsStore.CarrierWeights,
		DiskHeadroomEnabled:   func() bool { return !cfg.Distributed.DiskHeadroomDisabled },
		ModelLoadTimeout:      cfg.Distributed.ModelLoadTimeout,
		ModelLoadTimeoutFor:   modelLoadTimeoutFor,
		BackendInstallTimeout: cfg.Distributed.BackendInstallTimeoutOrDefault(),
		ModelLoadCeiling: nodes.ModelLoadCeilingFor(
			cfg.Distributed.BackendInstallTimeoutOrDefault(),
			cfg.Distributed.ModelLoadTimeoutOrDefault(),
		),
		ModelLoadWait:        cfg.Distributed.ModelLoadWait,
		ModelLoadStall:       cfg.Distributed.ModelLoadStall,
		LoadOptionsFinalizer: finalizeLoad,
	})
	router.StagingTracker().SetPublisher(broadcaster)
	if _, err := router.StagingTracker().SubscribeBroadcasts(broadcaster); err != nil {
		xlog.Warn("Failed to subscribe to staging progress broadcasts", "error", err)
	}
	if err := registry.StartTelemetrySync(ctx, broadcaster); err != nil {
		xlog.Warn("Failed to start the worker telemetry", "error", err)
	}

	reconciler := nodes.NewReplicaReconciler(nodes.ReplicaReconcilerOptions{
		Registry:          registry,
		Scheduler:         router,
		Unloader:          remoteUnloader,
		Adapter:           remoteUnloader,
		ClientFactory:     clientFactory,
		RegistrationToken: dataPlaneToken,
		DB:                db,
		Interval:          30 * time.Second,
		ScaleDownDelay:    5 * time.Minute,
		ProbeStaleAfter:   2 * time.Minute,
		PinnedResolver:    pinnedResolver,
	})

	xlog.Info("Worker pool enabled: this instance accepts workers that join with a join token",
		"registry", filepath.Join(cfg.DataPath, workerPoolDBFile), "authentication", cfg.Auth.Enabled)
	if cfg.WorkerAdmissionNeedsLocalOperator() {
		xlog.Info("Authentication is off, so a join token can be made and a worker approved only from this machine (a loopback address, no proxy)")
	}

	success = true
	return &WorkerPool{
		Registry:       registry,
		JoinTokens:     joinTokens,
		JoinLimiter:    cluster.NewJoinFailureLimiter(10, time.Minute),
		Settings:       settingsStore,
		Tunnels:        tunnels,
		Ownership:      ownership,
		Broadcaster:    broadcaster,
		Router:         router,
		Health:         healthMon,
		Reconciler:     reconciler,
		FileMgr:        fileMgr,
		ModelAdapter:   nodes.NewModelRouterAdapter(router),
		Unloader:       remoteUnloader,
		ModelCleanup:   modelCleanup,
		Clients:        clientFactory,
		WorkerHTTPDial: workerHTTPDial,
		db:             db,
		store:          store,
		bus:            broadcaster,
		routes:         routes,
		tunnelRoutes:   tunnelRoutes,
	}, nil
}

// attachWorkerPool sends the model loads of this instance through the router
// of the pool.
//
// The loader asks the router first, as a distributed frontend does. The fused
// router turns "no worker can serve this model" into a load on this machine
// when local_inference is auto, which is what an instance that is not
// distributed reports unless the operator chose otherwise. So an instance with
// a pool and no worker loads every model itself, as before, and a worker that
// joins takes the loads from then on.
//
// Nothing else changes form: the gallery service keeps its local model and
// backend managers, so installs and deletes act on this machine.
func (a *Application) attachWorkerPool(pool *WorkerPool) {
	a.modelLoader.SetRemoteUnloader(pool.Unloader)
	placement := func() model.Placement {
		p, err := model.ParsePlacement(a.ApplicationConfig().EffectiveLocalInference())
		if err != nil {
			// A value that cannot be read must not strand the models of a
			// single machine: this machine is where they always ran.
			return model.PlacementAuto
		}
		return p
	}
	a.modelLoader.SetModelRouter(nodes.NewFusedRouter(
		pool.ModelAdapter.AsModelRouter(), placement, nodes.NoWorkerCanServe(pool.Registry)))
	// The store lists the models of this process and the replicas on the
	// workers, so shutdown, the model list and the watchdog see both.
	// A pool that is built late finds models already loaded on this machine, so
	// the store wraps the one in use and keeps them.
	store := nodes.NewDistributedModelStore(
		a.modelLoader.ModelStore(),
		pool.Registry,
		nodes.WithClientFactory(pool.Clients),
	)
	a.modelLoader.SetModelStore(store)
	pool.Registry.AddReplicaRemovedHook(nodes.NewLocalStubInvalidator(pool.Registry, store))
}
