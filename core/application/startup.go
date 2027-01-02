package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/monitoring"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/routing/admission"
	"github.com/mudler/LocalAI/core/services/routing/billing"
	"github.com/mudler/LocalAI/core/services/routing/pii"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/core/services/storage"
	coreStartup "github.com/mudler/LocalAI/core/startup"
	"github.com/mudler/LocalAI/core/telemetry"
	"github.com/mudler/LocalAI/core/trace"
	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/pkg/signals"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/vram"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sanitize"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

func New(opts ...config.AppOption) (*Application, error) {
	options := config.NewApplicationConfig(opts...)
	// A stdio MCP server runs a command here: ask mcp_stdio before each start,
	// at the value it has at that moment.
	mcpTools.SetStdioPolicy(options.MCPStdioError)
	ctx, cleanupWorkspace := workspaceStartupCleanup(options.Context, options)
	options.Context = ctx

	// Store a copy of the startup config (env/CLI only, before file
	// loading): the settings endpoint uses it to tell env-provided API
	// keys apart from runtime-managed ones.
	startupConfigCopy := *options
	// The copy shares state behind pointers (the chat selection) with the
	// live configuration, so take the env values of the cluster settings
	// now, before the file or the cluster changes them.
	startupClusterEnv := config.EnvClusterSettings(options)
	startupClusterValues, _ := config.SplitClusterSettings(options.ToRuntimeSettings())
	// The runtime API keys start empty; the keys of the environment are a
	// source of their own.
	startupClusterValues.ApiKeys = &[]string{}

	// Merge persisted runtime settings BEFORE anything consumes options:
	// model-config defaults (ToConfigLoaderOptions), gallery services, the
	// watchdog, and the MITM listener are all configured from options
	// further down. Loading late (the old call site, after model configs
	// were read) meant boot-loaded models saw pre-file defaults for one
	// full restart. Env/CLI values win over the file (see
	// ApplyRuntimeSettingsAtStartup).
	loadStartupSettings(options)
	applyOfficialLibrariesAtStartup(options)

	// WithThreads no longer eagerly resolves 0 (so the settings merge can
	// tell "unset" from "env-set"); resolve the default (physical cores,
	// capped by the container CPU limit) now that env, CLI, and file have all
	// had their say.
	if options.Threads == 0 {
		options.Threads = xsysinfo.DefaultThreads()
		options.ThreadsAutoDetected = true
	}

	trace.ConfigureBackendTracePersistence(options.DataPath)
	application := newApplication(options)
	application.startupConfig = &startupConfigCopy
	application.startupClusterEnv = startupClusterEnv
	application.startupClusterValues = startupClusterValues
	startupComplete := false
	defer func() {
		if !startupComplete {
			cleanupWorkspace(application)
		}
	}()

	xlog.Info("Starting LocalAI", "threads", options.Threads, "modelsPath", options.SystemState.Model.ModelsPath)
	xlog.Info("LocalAI version", "version", internal.PrintableVersion())
	// ffmpeg is an outside program. Say at start that it is missing, so an
	// audio request does not fail later with no context.
	if ffmpeg, err := utils.FFmpegPath(); err != nil {
		xlog.Warn("ffmpeg is not available; audio conversion will fail", "error", err)
	} else {
		xlog.Debug("ffmpeg found", "path", ffmpeg)
	}

	// The account database is opened before the services start: the add-on
	// owner checks its callers against it in named-user mode, and has no
	// identity to check them with when it starts first.
	if options.Auth.Enabled {
		if err := ensureAuthDBDirs(options); err != nil {
			return nil, err
		}
		authDB, err := auth.InitDB(options.Auth.DatabaseURL, auth.WithMaxConns(options.Auth.DatabaseMaxConns))
		if err != nil {
			return nil, fmt.Errorf("failed to initialize auth database: %w", err)
		}
		application.authDB = authDB
	}

	sweepInterruptedUpdates(options)

	if err := application.start(); err != nil {
		if application.authDB != nil {
			_ = advisorylock.CloseLockPool(application.authDB)
			if sqlDB, e := application.authDB.DB(); e == nil {
				_ = sqlDB.Close()
			}
		}
		return nil, err
	}

	caps, err := xsysinfo.CPUCapabilities()
	if err == nil {
		xlog.Debug("CPU capabilities", "capabilities", caps)
	}
	gpus, err := xsysinfo.GPUs()
	if err == nil {
		xlog.Debug("GPU count", "count", len(gpus))
		for _, gpu := range gpus {
			xlog.Debug("GPU", "gpu", gpu.String())
		}
	}

	// Make sure directories exists
	if options.SystemState.Model.ModelsPath == "" {
		return nil, fmt.Errorf("models path cannot be empty")
	}

	err = os.MkdirAll(options.SystemState.Model.ModelsPath, 0o750)
	if err != nil {
		return nil, fmt.Errorf("unable to create ModelPath: %q", err)
	}

	// Reap *.partial downloads abandoned by a previous run (killed mid-transfer
	// by an OOM/restart, or stalled before cleanup could run). The 24h window
	// is well beyond any legitimate in-flight download, so this never trims an
	// active transfer; it just stops dead partials accumulating on the volume.
	if removed, cErr := downloader.CleanupStalePartialFiles(options.SystemState.Model.ModelsPath, 24*time.Hour); cErr != nil {
		xlog.Warn("Failed to reap stale partial downloads", "error", cErr)
	} else if removed > 0 {
		xlog.Info("Reaped stale partial downloads", "count", removed)
	}
	// Managed artifacts stage into a per-writer tree, which a crashed writer's
	// successor no longer overwrites for it, so the tree itself needs reaping
	// too. Sweeping here as well as on the materialization path is what
	// reclaims a volume whose abandoned artifact is never requested again.
	if removed, cErr := modelartifacts.SweepStalePartialTrees(options.SystemState.Model.ModelsPath, modelartifacts.PartialOrphanTTL, ""); cErr != nil {
		xlog.Warn("Failed to reap abandoned artifact partials", "error", cErr)
	} else if removed > 0 {
		xlog.Info("Reaped abandoned artifact partials", "count", removed)
	}
	recoverModelJournals(options)
	// Name the folders this user cannot write before creating the optional
	// ones, so that the warning shows even when a creation fails below.
	warnUnwritableFolders(options)
	// Without the generated content and upload folders LocalAI can still
	// serve the models it has; only the requests that write files fail. A
	// folder that this user may not create is named by the warning above, so
	// it does not stop the start. Any other error still does.
	if options.GeneratedContentDir != "" {
		err := os.MkdirAll(options.GeneratedContentDir, 0o750)
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("unable to create ImageDir: %q", err)
		}
	}
	if options.UploadDir != "" {
		err := os.MkdirAll(options.UploadDir, 0o750)
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("unable to create UploadDir: %q", err)
		}
	}

	// Create and migrate data directory
	if options.DataPath != "" {
		if err := os.MkdirAll(options.DataPath, 0o750); err != nil {
			return nil, fmt.Errorf("unable to create DataPath: %q", err)
		}
		// Migrate data from DynamicConfigsDir to DataPath if needed
		if options.DynamicConfigsDir != "" && options.DataPath != options.DynamicConfigsDir {
			migrateDataFiles(options.DynamicConfigsDir, options.DataPath)
		}
		// Keep the Sigstore trust data that verifies signed add-ons and
		// backends with the other persistent data. The default is under
		// $HOME, which a container may not be able to write and loses when
		// it is recreated.
		cosignverify.SetDefaultTUFCachePath(filepath.Join(options.DataPath, "cache", "sigstore"))
	}
	// Initialize auth database if auth is enabled
	if options.Auth.Enabled {
		// Auto-generate HMAC secret if not provided
		if options.Auth.APIKeyHMACSecret == "" {
			secretFile := filepath.Join(options.DataPath, ".hmac_secret")
			secret, err := loadOrGenerateHMACSecret(secretFile)
			if err != nil {
				return nil, fmt.Errorf("failed to initialize HMAC secret: %w", err)
			}
			options.Auth.APIKeyHMACSecret = secret
		}

		authDB := application.authDB
		xlog.Info("Auth enabled", "database", sanitize.URL(options.Auth.DatabaseURL))

		// Start session and expired API key cleanup goroutine
		go func() {
			ticker := time.NewTicker(1 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-options.Context.Done():
					return
				case <-ticker.C:
					if err := auth.CleanExpiredSessions(authDB); err != nil {
						xlog.Error("failed to clean expired sessions", "error", err)
					}
					if err := auth.CleanExpiredAPIKeys(authDB); err != nil {
						xlog.Error("failed to clean expired API keys", "error", err)
					}
				}
			}
		}()
	}
	application.initStudioStore()
	application.studioProvider = provider.New()
	application.studioProvider.Transport().SetLoadWait(options.ChatsModelLoadWait)

	// Initialize the OTel + Prometheus metric pipeline before any
	// counter is created. monitoring.NewLocalAIMetricsService calls
	// otel.SetMeterProvider, so any subsequent otel.Meter() call —
	// including billing.NewRecorder below — sees the real provider
	// rather than the no-op global. Initialising metrics later (in
	// core/http/app.go) leaves billing's counters bound to a no-op
	// meter and never reaches /metrics. We deliberately ignore
	// DisableMetrics here for ordering purposes; the HTTP middleware
	// that records api_call histograms is still gated.
	if !options.DisableMetrics {
		ms, err := monitoring.NewLocalAIMetricsService()
		if err != nil {
			xlog.Error("failed to initialize metrics provider", "error", err)
		} else {
			application.metricsService = ms
			// Bind the billing package's counters to the same meter the
			// metrics service exports. Without this, billing's counters
			// resolve via the OTel global and never reach /metrics.
			billing.SetMeter(ms.Meter)
		}
	}

	// Trace export is independent of metrics: an operator may want spans
	// without Prometheus, or the other way round. Setup is a no-op unless
	// OTEL_TRACES_EXPORTER enables OTLP. A broken exporter configuration is
	// logged and skipped — telemetry must not keep LocalAI from serving.
	if ts, terr := telemetry.Setup(options.Context); terr != nil {
		xlog.Error("failed to initialize trace exporter", "error", terr)
	} else {
		application.telemetryService = ts
	}

	// Wire the routing-module billing recorder. The recorder runs in
	// every mode (auth on/off, distributed/single-node) so that token
	// tracking is not gated on auth — a no-auth single-user box still
	// gets dashboards and `/api/usage` populated.
	//
	// fallbackUser is wired *unconditionally* when stats are enabled.
	// UsageMiddleware uses it as the attribution source whenever
	// auth.GetUser(c) is nil — that covers (a) no-auth deployments and
	// (b) internal callers under auth-on (cron flushers, distributed
	// worker callbacks) that hit a recordable endpoint without a user
	// in context. The billing.user_id_present invariant still rejects
	// empty IDs; LocalUser() returns a stable UUID per data path.
	if !options.DisableStats {
		var statsBackend billing.StatsBackend
		switch {
		case application.authDB != nil:
			statsBackend = billing.NewGormBackend(application.authDB, 0, 0)
			xlog.Info("stats: using auth DB for usage records")
		default:
			statsBackend = billing.NewMemoryBackend(0)
			xlog.Info("stats: using in-memory ring buffer (no-auth single-user mode)")
		}
		application.fallbackUser = billing.LocalUser(options.DataPath)
		application.statsRecorder = billing.NewRecorder(statsBackend)
		// Drain pending records on SIGTERM. The GORM backend buffers up
		// to maxPending (5k) records across a 5s flush tick, so without
		// this the last few seconds of usage disappear on graceful exit.
		signals.RegisterGracefulTerminationHandler(func() {
			_ = application.statsRecorder.Close()
		})
		xlog.Info("stats: fallback user wired", "local_user_id", application.fallbackUser.ID)
	} else {
		xlog.Info("stats: disabled by --disable-stats")
	}

	// Wire the PII filter subsystem. The redactor is now a stateless
	// handle — detection is driven by per-model NER detectors
	// (pii.detectors → the detector model's pii_detection policy), run
	// request-side by the chat middleware and the MITM input path. The
	// regex tier was removed; redaction is opt-in per model via
	// PIIIsEnabled(). The event store backs the /api/pii/events audit log.
	application.piiRedactor = &pii.Redactor{}
	application.piiEvents = pii.NewMemoryEventStore(0)

	// Wire the routing decision log. Always-on when stats are enabled —
	// the per-router admin page reads this as the live activity feed
	// and as input to drift checks for subsystem 5. Embedders may retain this
	// bounded log independently without enabling billing stats.
	if !options.DisableStats || options.RouterDecisionLog {
		application.routerDecisions = router.NewMemoryDecisionStore(0)
	}
	// Process-wide classifier cache shared across all route middlewares so
	// the embedding-cache stats endpoint sees a single source of truth.
	application.routerRegistry = router.NewRegistry()

	// Failover chains: probe targets and track which one is active per
	// chain. WithOnWarmChanged pins and preloads warm local targets so a
	// switch to them does not wait for a cold load.
	application.failoverManager = failover.New(application.ModelConfigLoader(),
		failover.WithProber(failover.NewProber(failoverLoadedBackend(application.ModelLoader()), options.ProxyAPIKeyEnvLookup)),
		failover.WithOnWarmChanged(application.applyFailoverWarmTargets),
		failover.WithConstrained(application.limitedP2PRemote),
	)
	// The assistant client was built in start() (above), before this
	// manager existed; wire it now so list_failover_chains /
	// pin_failover_target / unpin_failover_target see real chains.
	if application.assistantClient != nil {
		application.assistantClient.Failover = application.failoverManager
		application.assistantClient.Chains = application.failoverManager
		application.assistantClient.P2P = application.P2P()
		application.assistantClient.P2PSplit = application.P2PSplit()
		application.assistantClient.SplitDetacher = application
	}

	// Subsystem 5: admission control. Limiter is always wired so a
	// model that gains a limits: block via gallery install or YAML
	// edit takes effect on the next restart without conditional plumbing.
	application.admissionLimiter = admission.New()

	// Initialize distributed mode services (NATS, object storage, node registry)
	// revisionStore is built inside the distributed block below but used after
	// the model configs are loaded, so it is declared out here.
	var revisionStore modeladmin.RevisionStore
	// modelConfigResync is built there too, and started only once the model
	// configs are loaded: a pass against an empty loader would treat every
	// model as new.
	var modelConfigResync *modeladmin.DirectoryResync

	distSvc, err := initDistributed(options, application.authDB, application.ModelConfigLoader(),
		&failoverPinnedResolver{base: application.ModelConfigLoader(), fm: application.failoverManager})
	if err != nil {
		return nil, fmt.Errorf("distributed mode initialization failed: %w", err)
	}
	if distSvc != nil {
		application.distributed = distSvc
		// Before the cluster settings attach: they can start the P2P layer.
		if err := application.startP2PCluster(); err != nil {
			return nil, err
		}
		// Before failoverManager.Run starts below: the gate and sync must be
		// in place for its first tick.
		application.startFailoverDistributed(options.Context)
		// Before the watchdog starts: in distributed mode the stored memory
		// settings win over env and the file.
		application.startClusterSettings(options.Context)
		// Wire remote model unloader so ShutdownModel works for remote nodes
		// Uses NATS to tell serve-backend nodes to Free + kill their backend process
		application.modelLoader.SetRemoteUnloader(distSvc.Unloader)
		// Wire ModelRouter so grpcModel() delegates to SmartRouter in distributed mode
		// The placement is read on every load from the live config, so the
		// local_inference setting needs no restart. The default is disabled:
		// the frontend never runs a model itself.
		placement := func() model.Placement {
			p, err := model.ParsePlacement(application.ApplicationConfig().EffectiveLocalInference())
			if err != nil {
				return model.PlacementDisabled
			}
			return p
		}
		application.modelLoader.SetModelRouter(nodes.NewFusedRouter(
			distSvc.ModelAdapter.AsModelRouter(), placement, nodes.NoWorkerCanServe(distSvc.Registry)))
		// Wire DistributedModelStore so shutdown/list/watchdog can find remote models
		distStore := nodes.NewDistributedModelStore(
			model.NewInMemoryModelStore(),
			distSvc.Registry,
			nodes.WithClientFactory(distSvc.Clients),
		)
		application.modelLoader.SetModelStore(distStore)
		// Drop the local stub when a model's last replica leaves the registry.
		// The store reports local stubs UNION registry rows, and every removal
		// path deletes the row only, so without this the frontend keeps
		// reporting a model as loaded long after the replica is gone.
		// Registered unconditionally: this is independent of the prefix cache.
		distSvc.Registry.AddReplicaRemovedHook(
			nodes.NewLocalStubInvalidator(distSvc.Registry, distStore),
		)
		// Start health monitor
		distSvc.Health.Start(options.Context)
		// Start replica reconciler for auto-scaling model replicas
		if distSvc.Reconciler != nil {
			go distSvc.Reconciler.Run(options.Context)
		}
		go distSvc.ModelCleanup.Run(options.Context)
		// Start ephemeral file cleanup
		storage.StartEphemeralCleanup(options.Context, distSvc.FileMgr, 0, 0)
		// Wire NATS and gallery store into GalleryService for cross-instance progress/cancel
		if application.galleryService != nil {
			application.galleryService.SetNATSClient(distSvc.Broadcaster)
			if distSvc.DistStores != nil && distSvc.DistStores.Gallery != nil {
				// Clean up stale in-progress operations from previous crashed instances
				if _, err := distSvc.DistStores.Gallery.CleanStale(30 * time.Minute); err != nil {
					xlog.Warn("Failed to clean stale gallery operations", "error", err)
				}
				application.galleryService.SetGalleryStore(distSvc.DistStores.Gallery)

				// Reap stale ops periodically, not just at boot: an op orphaned by
				// a replica that died mid-install (its foreground handler goroutine
				// gone) would otherwise linger "processing" in the UI until the next
				// restart. 30m matches the install/upgrade ceiling so a genuinely
				// slow op is never reaped out from under itself.
				gsvc := application.galleryService
				go func() {
					ticker := time.NewTicker(15 * time.Minute)
					defer ticker.Stop()
					for {
						select {
						case <-options.Context.Done():
							return
						case <-ticker.C:
							if _, err := gsvc.ReapStaleOperations(30 * time.Minute); err != nil {
								xlog.Warn("Failed to reap stale gallery operations", "error", err)
							}
						}
					}
				}()
			}
			// Hydrate from the store first so the wildcard subscriber finds an
			// already-populated statuses map for any operations still in flight
			// on a peer replica.
			if err := application.galleryService.Hydrate(); err != nil {
				xlog.Warn("Gallery service hydrate failed", "error", err)
			}
			// Bind cache-invalidation handler before SubscribeBroadcasts so the
			// first inbound event is already routed. Peer replicas install a
			// model and broadcast on SubjectCacheInvalidateModels; this
			// callback re-runs LoadModelConfigsFromPath so a subsequent chat
			// completion that load-balances onto this replica finds the new
			// config. The originating replica reloads inline in modelHandler
			// and never enters this path.
			gs := application.galleryService
			sys := options.SystemState
			cfgLoaderOpts := options.ToConfigLoaderOptions()
			modelRevisionLifecycle := application.ModelRevisionLifecycle()
			gs.SetModelRevisionLifecycle(modelRevisionLifecycle)
			// Captured here, used after the model configs are loaded below: the
			// resync reads the loader, which is still empty at this point.
			revisionStore = modeladmin.NewRevisionStore(distSvc.Registry, modelRevisionLifecycle)
			modelConfigResync = modeladmin.NewDirectoryResync(application.ModelConfigLoader(), sys.Model.ModelsPath, modelRevisionLifecycle, cfgLoaderOpts...)
			gs.OnModelsChanged = func(evt messaging.CacheInvalidateEvent) {
				// ApplyRemoteChange honors the op: a "delete" prunes the element
				// (a reload-from-path is additive and cannot drop it), anything
				// else reloads from disk; a named element's running instance is
				// shut down so the new config takes effect. The originating
				// replica reloads inline and never depends on this path.
				if err := modeladmin.ApplyRemoteChange(options.Context, application.ModelConfigLoader(), sys.Model.ModelsPath, evt, modelRevisionLifecycle, cfgLoaderOpts...); err != nil {
					xlog.Warn("Failed to apply peer model config change", "error", err)
				}
			}
			if err := application.galleryService.SubscribeBroadcasts(); err != nil {
				xlog.Warn("Gallery service subscribe failed", "error", err)
			}
			// Wire distributed model/backend managers so delete propagates to workers
			application.galleryService.SetModelManager(
				nodes.NewDistributedModelManager(options, application.modelLoader, distSvc.Unloader),
			)
			application.galleryService.SetBackendManager(
				nodes.NewDistributedBackendManager(options, application.modelLoader, distSvc.Unloader, distSvc.Registry, application.galleryService),
			)
		}
	}

	// The worker pool of a single-machine instance (--accept-workers). Nil by
	// default, built at start with true, built at the first call that needs it
	// with auto, and never built in distributed mode.
	if distSvc == nil {
		if err := application.startWorkerPool(); err != nil {
			return nil, fmt.Errorf("worker pool initialization failed: %w", err)
		}
	}

	// The join of this instance to another one as a worker, after the pool:
	// its loop check reads the workers of the pool.
	application.startInstanceJoin()

	// Before anything installs or deletes.
	application.startChangeLog()

	// Storage reclaim deletes through the gallery service, whose model manager
	// the distributed wiring above may have replaced.
	application.startStorageReclaim()

	// The notification center needs the cluster message bus for its fan-out, so
	// it starts after distributed wiring. It does not depend on the chats.
	application.initNotifications()
	// Before the first load, so every process gets a stored record.
	application.configureBackendLogs()
	// Before the first load, and after the router and the message bus exist.
	if err := application.recordLoadOutcomes(options.Context); err != nil {
		return nil, fmt.Errorf("load outcomes initialization failed: %w", err)
	}
	application.announceOperations()
	application.announceMemoryEvictions()
	// The chats service needs the cluster message bus, so it starts after distributed wiring.
	if err := application.initStudioFiles(); err != nil {
		return nil, err
	}
	application.initStudioService()
	if err := application.initPlugins(); err != nil {
		return nil, err
	}

	if err := coreStartup.InstallModels(options.Context, application.GalleryService(), options.Galleries, options.BackendGalleries, options.SystemState, application.ModelLoader(), options.EnforcePredownloadScans, options.AutoloadBackendGalleries, options.RequireBackendIntegrity, nil, options.ModelsURL...); err != nil {
		xlog.Error("error installing models", "error", err)
	}

	for _, backend := range options.ExternalBackends {
		if err := galleryop.InstallExternalBackend(options.Context, options.BackendGalleries, options.SystemState, application.ModelLoader(), nil, backend, "", "", false, options.RequireBackendIntegrity); err != nil {
			xlog.Error("error installing external backend", "error", err)
		}
	}

	// Attach the GGUF header cache now, before any model config is loaded, so the
	// first load already starts from the shared file.
	// Only an ID the operator set keys a per-instance file; a generated ID would
	// give every restart its own file.
	cacheInstanceID := ""
	if !options.Distributed.InstanceIDGenerated {
		cacheInstanceID = options.Distributed.InstanceID
	}
	config.ConfigureGGUFHeaderCache(options.Context, options.DataPath, cacheInstanceID)

	configLoaderOpts := options.ToConfigLoaderOptions()

	if err := application.ModelConfigLoader().LoadModelConfigsFromPath(options.SystemState.Model.ModelsPath, configLoaderOpts...); err != nil {
		xlog.Error("error loading config files", "error", err)
	}

	if err := gallery.RegisterBackends(options.SystemState, application.ModelLoader()); err != nil {
		xlog.Error("error registering external backends", "error", err)
	}

	// Start background upgrade checker for backends.
	// In distributed mode, uses PostgreSQL advisory lock so only one frontend
	// instance runs periodic checks (avoids duplicate upgrades across replicas).
	if len(options.BackendGalleries) > 0 && !options.DisableBackendInstall {
		// Pass a lazy getter for the backend manager so the checker always
		// uses the active one — DistributedBackendManager is swapped in above
		// and asks workers for their installed backends, which is what
		// upgrade detection needs in distributed mode.
		bmFn := func() galleryop.BackendManager { return application.GalleryService().BackendManager() }
		uc := NewUpgradeChecker(options, application.ModelLoader(), application.distributedDB(), bmFn)
		application.upgradeChecker = uc
		// Library backends follow the same auto_upgrade_backends switch.
		uc.SetLibraryBackends(func() libraryUpgrader {
			if l := application.BackendLibrary(); l != nil {
				return l
			}
			return nil
		})
		uc.SetLibraryRefresh(application.refreshBackendLibraries)
		uc.SetLoadedModels(application.loadedModels)
		uc.SetAutoLocked(application.backendSwitchLocked)
		// A request that proves a backend is older than the server marks it
		// stale; refresh the upgrade cache so /backends/upgrades shows it.
		gallery.SetStaleBackendNotifier(uc.TriggerCheck)
		// Refresh the upgrade cache the moment a backend op finishes — otherwise
		// the UI keeps showing a just-upgraded backend as upgradeable until the
		// next 6-hour tick. TriggerCheck is non-blocking.
		if gs := application.GalleryService(); gs != nil {
			gs.OnBackendOpCompleted = uc.TriggerCheck
		}
		uc.SetAnnouncer(application.updateEmitter())
		uc.SetAutoRuns(application.autoRunner())
		go uc.Run(options.Context)
	}

	// The update check of gallery models: single-runner, never installs.
	if len(options.Galleries) > 0 {
		application.startModelUpdates()
	}

	// The server-owned upgrade runs, fed by the two checks above and the
	// add-on owner's check.
	application.startUpgradeRuns()

	// Wire gallery generation counter into VRAM caches so they invalidate
	// when gallery data refreshes instead of using a fixed TTL.
	vram.SetGalleryGenerationFunc(gallery.GalleryGeneration)
	if options.AutoloadGalleries {
		if options.VRAMPersistentCache {
			// Remote GGUF probes can transfer substantial metadata. Keep successful
			// results across restarts so the startup warmer does not repeat that work.
			vram.ConfigurePersistentCache(filepath.Join(options.SystemState.Model.ModelsPath, "..", "cache", "vram"), 24*time.Hour)
		}

		// Fill those caches ahead of the first visitor. An estimate for an entry
		// nobody has asked about yet costs a remote probe of its weight files, and
		// the model gallery asks for one per row, so without this the first page
		// spends seconds filling in its own sizes while somebody watches it.
		// Non-blocking, and bounded: see DefaultEstimateWarmConfig.
		gallery.WarmEstimateCache(options.Context, options.Galleries, options.SystemState, gallery.EstimateWarmConfigFromEnv())
	}

	if options.ConfigFile != "" {
		if err := application.ModelConfigLoader().LoadMultipleModelConfigsSingleFile(options.ConfigFile, configLoaderOpts...); err != nil {
			xlog.Error("error loading config file", "error", err)
		}
	}

	if err := application.ModelConfigLoader().PreloadWithContext(options.Context, options.SystemState.Model.ModelsPath); err != nil {
		xlog.Error("error downloading models", "error", err)
	}

	// Reconcile stored revisions after both config sources are loaded and
	// preloading has finalized artifact bindings. Inference can establish a
	// revision but cannot replace one that is stale after an offline edit.
	if revisionStore != nil {
		if err := modeladmin.ResyncModelConfigRevisions(options.Context, application.ModelConfigLoader(), options, revisionStore); err != nil {
			xlog.Warn("Failed to resync model config revisions", "error", err)
		}
	}

	application.resyncPoolRevisions(options.Context, application.Workers())

	// Catch up on model config changes whose invalidation this frontend
	// missed. NATS keeps no history, so a change published while this
	// frontend was disconnected is otherwise never applied here. Every
	// frontend runs its own pass against the shared models directory; the
	// pass is idempotent, so no leader is needed.
	if modelConfigResync != nil && distSvc != nil {
		modelConfigResync.Start(options.Context, options.Distributed.ModelConfigResyncIntervalOrDefault(), distSvc.Broadcaster)
	}

	// Preloads run outside the operation loop, so they do not get the
	// availability the loop stamps on each op; it comes from the same manager.
	preloadOptions := []gallery.InstallOption{gallery.WithArtifactMaterializer(options.ModelArtifactMaterializer)}
	if gs := application.GalleryService(); gs != nil {
		preloadOptions = append(preloadOptions, gallery.WithBackendAvailability(gs.BackendManager().BackendAvailable))
	}

	if options.PreloadJSONModels != "" {
		if err := galleryop.ApplyGalleryFromString(options.SystemState, application.ModelLoader(), options.EnforcePredownloadScans, options.AutoloadBackendGalleries, options.Galleries, options.BackendGalleries, options.PreloadJSONModels, options.RequireBackendIntegrity, preloadOptions...); err != nil {
			return nil, err
		}
	}

	if options.PreloadModelsFromPath != "" {
		if err := galleryop.ApplyGalleryFromFile(options.SystemState, application.ModelLoader(), options.EnforcePredownloadScans, options.AutoloadBackendGalleries, options.Galleries, options.BackendGalleries, options.PreloadModelsFromPath, options.RequireBackendIntegrity, preloadOptions...); err != nil {
			return nil, err
		}
	}

	if options.Debug {
		for _, v := range application.ModelConfigLoader().GetAllModelsConfigs() {
			xlog.Debug("Model", "name", v.Name, "config", v)
		}
	}

	// Wire the cloudproxy MITM listener. Opt-in: empty MITMListen
	// means "no MITM" — operators must explicitly choose to start
	// it because clients have to install the generated CA cert.
	// The handler reuses the global redactor + event store so an
	// admin who's already configured PII filtering for direct API
	// traffic doesn't need a parallel config for MITM traffic.
	// Runs after loadRuntimeSettingsFromFile so a listener configured
	// via /api/settings is brought back up across restarts.
	startMITMIfConfigured(application, options)

	application.ModelLoader().SetBackendLoggingEnabled(options.EnableBackendLogging)
	application.startPromptCache(options)
	application.startLocalTelemetry(options)
	application.startWorkerHistory()

	// Safety-net cleanup if the application context is cancelled without
	// the caller invoking Shutdown directly. This is fire-and-forget — it
	// races binary exit and is unreliable in tests; the deterministic path
	// is application.Shutdown(), which Shutdown's sync.Once dedupes with
	// this goroutine.
	go func() {
		<-options.Context.Done()
		xlog.Debug("Context canceled, shutting down")
		if err := application.Shutdown(); err != nil {
			xlog.Error("error while stopping all grpc backends", "error", err)
		}
	}()

	// Initialize watchdog with current settings (after loading from file)
	initializeWatchdog(application, options)
	application.watchdogReady.Store(true)

	if options.LoadToMemory != nil && !options.SingleBackend {
		for _, m := range options.LoadToMemory {
			xlog.Debug("Auto loading model into memory from file", "model", m)
			// Same path as POST /backend/load: a realtime pipeline model expands
			// to its sub-models, and load failures are recorded as model_load
			// traces.
			if _, err := backend.PreloadModelByName(options.Context, application.ModelConfigLoader(), application.ModelLoader(), options, application.FailoverManager(), m); err != nil {
				return nil, err
			}
		}
	}

	// Remotes: the model configs are loaded and the distributed
	// services exist, so the service can write entries and resolve keys. The
	// refresh runs in the background and never delays startup.
	application.startRemotes(options.Context)

	// The P2P layer, in the mode of the settings. A failure leaves it off and
	// the status says why; it never fails the startup.
	_ = application.StartP2PNet()

	// Start the failover scheduler: it syncs chains from config, runs
	// liveness/recovery probes and dwell-based fail-back. Run is the only
	// caller of Sync in production so onWarm callbacks stay ordered.
	application.registerFailoverMetrics()
	go application.failoverManager.Run(options.Context)

	// Watch the configuration directory
	startWatcher(options)

	// Everything that must happen before this process can serve a request has
	// happened. Flip readiness last, and only on the success path — the early
	// `return nil, err` exits above abort startup, and an application that
	// never finished starting must never report itself ready.
	application.markStartupComplete()

	xlog.Info("core/startup process completed!")
	startupComplete = true
	return application, nil
}

func startWatcher(options *config.ApplicationConfig) {
	if options.DynamicConfigsDir == "" {
		// No need to start the watcher if the directory is not set
		return
	}

	if _, err := os.Stat(options.DynamicConfigsDir); err != nil {
		if os.IsNotExist(err) {
			// We try to create the directory if it does not exist and was specified
			if err := os.MkdirAll(options.DynamicConfigsDir, 0o700); err != nil {
				xlog.Error("failed creating DynamicConfigsDir", "error", err)
			}
		} else {
			// something else happened, we log the error and don't start the watcher
			xlog.Error("failed to read DynamicConfigsDir, watcher will not be started", "error", err)
			return
		}
	}

	configHandler := newConfigFileHandler(options)
	if err := configHandler.Watch(); err != nil {
		xlog.Error("failed creating watcher", "error", err)
	}
}

// loadRuntimeSettingsFromFile merges runtime_settings.json into options
// with env-over-file precedence. Field coverage and the precedence rules
// live in the config registry (ApplyRuntimeSettingsAtStartup); this wrapper
// only handles the file read. No-op when DynamicConfigsDir is unset.
func loadRuntimeSettingsFromFile(options *config.ApplicationConfig) {
	if options.DynamicConfigsDir == "" {
		return
	}
	// ReadPersistedSettings treats a missing file as zero settings, so probe
	// for it here only to keep the log honest: "loaded" must mean a file was
	// actually read, not that we merged an all-nil struct.
	if _, err := os.Stat(filepath.Join(options.DynamicConfigsDir, "runtime_settings.json")); os.IsNotExist(err) && !options.Distributed.Enabled {
		xlog.Debug("runtime_settings.json not found, using defaults")
		return
	}
	settings, err := options.ReadPersistedSettings()
	if err != nil {
		xlog.Warn("failed to read runtime_settings.json", "error", err)
		return
	}
	if options.Distributed.Enabled {
		// The cluster store owns the memory settings in distributed mode. A
		// copy in this frontend's file would make it differ from the others
		// until the cluster document is applied, and for every setting the
		// document does not hold.
		var memory config.RuntimeSettings
		memory, settings = config.SplitMemorySettings(settings)
		if keys := memory.SetKeys(); len(keys) > 0 {
			xlog.Warn("Ignoring the memory settings in runtime_settings.json: in distributed mode they are cluster settings. Change them in Settings.", "keys", keys)
		}
		// Once the frontend has joined the cluster (it holds a cache of the
		// cluster document), the cluster-wide settings of the file are
		// ignored too: the file keeps them only for a rollback. Until the
		// cluster settings are applied, and if the database cannot be
		// reached, run with the last cluster runtime document this frontend
		// applied. Before the first join the file's values apply until
		// then, as before the upgrade: the defaults could be looser (no API
		// keys, for one).
		if options.HasClusterSettingsCache() {
			var cluster config.RuntimeSettings
			cluster, settings = config.SplitClusterSettings(settings)
			if keys := cluster.SetKeys(); len(keys) > 0 {
				xlog.Info("Ignoring the cluster-wide settings in runtime_settings.json: in distributed mode they are cluster settings. Change them in Settings.", "keys", keys)
			}
		}
		cached, err := options.ReadClusterSettingsCache()
		if err != nil {
			xlog.Warn("failed to read the cached cluster settings", "error", err)
		}
		// The env and flags of this frontend are a floor the cached
		// document cannot lower, as for the live one (a value given
		// explicitly at its default included).
		if floor := config.StricterSettings(config.EnvClusterSettings(options), cached); !floor.IsEmpty() {
			cached.MergeNonNil(floor)
		}
		settings.MergeNonNil(cached)
		if settings.ApiKeys != nil {
			options.SetAPIKeys(config.APIKeysFromRuntime, *settings.ApiKeys)
		}
	}
	options.ApplyRuntimeSettingsAtStartup(&settings)
	xlog.Debug("Runtime settings loaded from runtime_settings.json")
}

// initializeWatchdog initializes the watchdog with current ApplicationConfig settings
func initializeWatchdog(application *Application, options *config.ApplicationConfig) {
	// Get effective max active backends (considers both MaxActiveBackends and deprecated SingleBackend)
	lruLimit := options.GetEffectiveMaxActiveBackends()
	application.ModelLoader().SetModelSwap(options.ModelSwapEnabled())

	// Create watchdog if enabled OR if LRU limit is set OR if memory reclaimer is enabled
	if options.WatchDog || lruLimit > 0 || options.MemoryReclaimerEnabled || options.VRAMRequirementEviction {
		wd := model.NewWatchDog(
			model.WithProcessManager(application.ModelLoader()),
			model.WithBusyTimeout(options.WatchDogBusyTimeout),
			model.WithIdleTimeout(options.WatchDogIdleTimeout),
			model.WithWatchdogInterval(options.WatchDogInterval),
			model.WithBusyCheck(options.WatchDogBusy),
			model.WithIdleCheck(options.WatchDogIdle),
			model.WithLRULimit(lruLimit),
			model.WithMemoryReclaimer(options.MemoryReclaimerEnabled, options.MemoryReclaimerThreshold),
			model.WithForceEvictionWhenBusy(options.ForceEvictionWhenBusy),
			model.WithSizeAwareEviction(options.SizeAwareEviction),
			model.WithVRAMRequirementEviction(options.VRAMRequirementEviction),
		)
		application.ModelLoader().SetWatchDog(wd)

		// Initialize ModelLoader LRU eviction retry settings
		application.ModelLoader().SetLRUEvictionRetrySettings(
			options.LRUEvictionMaxRetries,
			options.LRUEvictionRetryInterval,
		)

		// Sync per-model state from configs to the watchdog. Without this,
		// `pinned: true` and `concurrency_groups:` are only honored after a
		// settings-driven RestartWatchdog and never at boot.
		application.SyncPinnedModelsToWatchdog()
		application.SyncModelGroupsToWatchdog()

		// Start watchdog goroutine if any periodic checks are enabled
		// LRU eviction doesn't need the Run() loop - it's triggered on model load
		// But memory reclaimer needs the Run() loop for periodic checking
		if options.WatchDogBusy || options.WatchDogIdle || options.MemoryReclaimerEnabled {
			go wd.Run()
		}

		go func() {
			<-options.Context.Done()
			xlog.Debug("Context canceled, shutting down")
			wd.Shutdown()
		}()
	}
}

// loadOrGenerateHMACSecret loads an HMAC secret from the given file path,
// or generates a random 32-byte secret and persists it if the file doesn't exist.
func loadOrGenerateHMACSecret(path string) (string, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err == nil {
		secret := string(data)
		if len(secret) >= 32 {
			return secret, nil
		}
	}

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate HMAC secret: %w", err)
	}
	secret := hex.EncodeToString(b)

	if err := fsperm.WriteFile(path, []byte(secret), 0o600); err != nil {
		return "", fmt.Errorf("failed to persist HMAC secret: %w", err)
	}

	xlog.Info("Generated new HMAC secret for API key hashing", "path", path)
	return secret, nil
}

// migrateDataFiles moves persistent data files from the old config directory
// to the new data directory. Only moves files that exist in src but not in dst.
func migrateDataFiles(srcDir, dstDir string) {
	// Files and directories to migrate
	items := []string{
		"agent_tasks.json",
		"agent_jobs.json",
		"collections",
		"assets",
	}

	migrated := false
	for _, item := range items {
		srcPath := filepath.Join(srcDir, item)
		dstPath := filepath.Join(dstDir, item)

		// Only migrate if source exists and destination does not
		if _, err := os.Stat(srcPath); os.IsNotExist(err) {
			continue
		}
		if _, err := os.Stat(dstPath); err == nil {
			continue // destination already exists, skip
		}

		if err := os.Rename(srcPath, dstPath); err != nil {
			xlog.Warn("Failed to migrate data file, will copy instead", "src", srcPath, "dst", dstPath, "error", err)
			// os.Rename fails across filesystems, fall back to leaving in place
			// and log a warning for the user to manually move
			xlog.Warn("Data file remains in old location, please move manually", "src", srcPath, "dst", dstPath)
			continue
		}
		migrated = true
		xlog.Info("Migrated data file to new data path", "src", srcPath, "dst", dstPath)
	}

	if migrated {
		xlog.Info("Data migration complete", "from", srcDir, "to", dstDir)
	}
}

// registerFailoverMetrics must not retain a manager on the global provider
// when this application has metrics disabled.
func (a *Application) registerFailoverMetrics() {
	if a.applicationConfig.DisableMetrics || a.metricsService == nil {
		return
	}
	failover.RegisterMetrics(a.failoverManager, a.metricsService.Meter)
}

// loadStartupSettings freezes the resolver preference after the persisted
// settings merge, before installation and registration consume system state.
// Runtime API and file-watcher updates deliberately do not repeat this step.
func loadStartupSettings(options *config.ApplicationConfig) {
	loadRuntimeSettingsFromFile(options)
	options.SystemState.PreferDevelopmentBackends = options.PreferDevelopmentBackends || options.SystemState.PreferDevelopmentBackends
}

// ensureAuthDBDirs creates the directories the auth database file lives in.
// The database opens before the general directory setup, and its default
// location is inside the data directory, which may not exist on first start.
// Directories keep the 0750 mode of the later setup. PostgreSQL URLs and
// in-memory databases have no directory.
func ensureAuthDBDirs(options *config.ApplicationConfig) error {
	if options.DataPath != "" {
		if err := os.MkdirAll(options.DataPath, 0o750); err != nil {
			return fmt.Errorf("unable to create DataPath: %q", err)
		}
	}
	u := options.Auth.DatabaseURL
	if strings.HasPrefix(u, "postgres://") || strings.HasPrefix(u, "postgresql://") {
		return nil
	}
	if i := strings.IndexByte(u, '?'); i >= 0 {
		u = u[:i]
	}
	u = strings.TrimPrefix(u, "file:")
	if u == "" || u == ":memory:" || strings.HasPrefix(u, ":memory:") {
		return nil
	}
	if dir := filepath.Dir(u); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("unable to create the auth database directory: %w", err)
		}
	}
	return nil
}

// workspaceStartupCleanup owns startup resources when workspace initialization
// can fail fatally: configured S3 (with or without auth), or PostgreSQL metadata.
// It returns the context that startup runs in and the cleanup. Without those
// setups it returns ctx itself and a no-op: it never cancels the caller's
// context or changes legacy JSON/SQLite without S3.
func workspaceStartupCleanup(ctx context.Context, options *config.ApplicationConfig) (context.Context, func(*Application)) {
	postgres := options.Auth.Enabled && (strings.HasPrefix(options.Auth.DatabaseURL, "postgres://") || strings.HasPrefix(options.Auth.DatabaseURL, "postgresql://"))
	if options.Distributed.StorageURL == "" && !postgres {
		// A failed start leaves no server to shut down, but the workspace index
		// keeps its log file open. Windows cannot remove an open file, so it
		// is released here rather than at process exit.
		return ctx, func(a *Application) {
			if a.studioTextIndexStop != nil {
				a.studioTextIndexStop()
			}
			if a.studioFilesIndex != nil {
				_ = a.studioFilesIndex.Close()
				a.studioFilesIndex = nil
			}
			// The upgrade runs keep a SQLite file of their own under the data
			// path, opened before the later steps that can still fail. Left
			// open, Windows cannot remove it.
			a.stopUpgradeRuns()
			a.stopChangeLog()
			a.stopWorkerHistory()
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	return ctx, func(a *Application) {
		cancel() // stop background work before shutting down its dependencies
		_ = a.Shutdown()
		if a.authDB != nil {
			_ = advisorylock.CloseLockPool(a.authDB)
			if db, err := a.authDB.DB(); err == nil {
				_ = db.Close()
			}
		}
	}
}

// containerPermissionsDocs is the docs section on the user a container runs
// as and the folders it must be able to write.
const containerPermissionsDocs = "https://localai.io/docs/start/install/containers/#container-user-and-permissions"

// warnUnwritableFolders logs one warning that names every folder LocalAI
// writes to but cannot. A folder that exists passes MkdirAll even when this
// user cannot write it, so without this check the failure shows only at the
// first install or upload. It never stops the start: a server that cannot
// install can still serve the models it has.
func warnUnwritableFolders(options *config.ApplicationConfig) {
	home, _ := os.UserHomeDir()
	folders := []system.Folder{
		{Name: "models", Path: options.SystemState.Model.ModelsPath},
		{Name: "backends", Path: options.SystemState.Backend.BackendsPath},
		{Name: "data", Path: options.DataPath},
		{Name: "config", Path: options.DynamicConfigsDir},
		{Name: "generated", Path: options.GeneratedContentDir},
		{Name: "upload", Path: options.UploadDir},
		{Name: "staging", Path: options.SystemState.StagingPath},
		{Name: "home", Path: home},
		{Name: "temp", Path: os.TempDir()},
	}
	bad := system.CheckWritable(folders)
	if len(bad) == 0 {
		return
	}
	xlog.Warn("LocalAI cannot write to some of its folders; installs, uploads and caches that use them will fail. Give the folders to the user LocalAI runs as, or run it as their owner. See "+containerPermissionsDocs,
		"folders", system.FormatUnwritable(bad), "uid", os.Getuid(), "gid", os.Getgid())
}
