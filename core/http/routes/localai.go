package routes

import (
	"context"

	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery/remotemodel"
	addonendpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	compressionservice "github.com/mudler/LocalAI/core/services/compression"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/monitoring"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/routing/pii"
	"github.com/mudler/LocalAI/core/services/routing/piiadapter"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/tokens"
	echoswagger "github.com/swaggo/echo-swagger"
)

// RegisterLibrarySourceRoutes registers the library-source routes. On a
// combined or owner process they work on the local store. On a frontend with
// add-ons on they forward to the owner, which is the only writer, after the
// actor middleware. On a frontend with add-ons off there is no owner to reach,
// and they answer unavailable.
func RegisterLibrarySourceRoutes(router *echo.Echo, app *application.Application, appConfig *config.ApplicationConfig, adminMiddleware echo.MiddlewareFunc) {
	librarySources := localai.LibrarySourcesEndpoints{Admin: app.LibraryAdmin()}
	mws := []echo.MiddlewareFunc{adminMiddleware}
	if app.AddonFrontend() {
		if !app.AddonsEnabled() {
			refuse := middleware.LibrarySourcesOnOwner()
			router.GET("/api/library/sources", refuse, adminMiddleware)
			router.POST("/api/library/sources", refuse, adminMiddleware)
			router.POST("/api/library/sources/:id/enable", refuse, adminMiddleware)
			router.POST("/api/library/sources/:id/disable", refuse, adminMiddleware)
			router.PUT("/api/library/sources/:id", refuse, adminMiddleware)
			router.DELETE("/api/library/sources/:id", refuse, adminMiddleware)
			return
		}
		mws = append(mws, localai.LibraryActor(app))
	}
	router.GET("/api/library/sources", librarySources.List(), mws...)
	router.POST("/api/library/sources", librarySources.Add(), mws...)
	router.POST("/api/library/sources/:id/enable", librarySources.SetEnabled(true), mws...)
	router.POST("/api/library/sources/:id/disable", librarySources.SetEnabled(false), mws...)
	router.PUT("/api/library/sources/:id", librarySources.Update(), mws...)
	router.DELETE("/api/library/sources/:id", librarySources.Remove(), mws...)
}

func RegisterLocalAIRoutes(router *echo.Echo,
	requestExtractor *middleware.RequestExtractor,
	cl *config.ModelConfigLoader,
	ml *model.ModelLoader,
	appConfig *config.ApplicationConfig,
	galleryService *galleryop.GalleryService,
	opcache *galleryop.OpCache,
	evaluator *templates.Evaluator,
	app *application.Application,
	adminMiddleware echo.MiddlewareFunc,
	mcpMw echo.MiddlewareFunc) {

	// Themed index first, then the library's wildcard for its own assets.
	RegisterSwaggerTheme(router)
	router.GET("/swagger/*", echoswagger.EchoWrapHandler(func(c *echoswagger.Config) {
		c.URLs = []string{"doc.json"}
	}))

	// Library sources of the add-on, backend and model kinds: the same store
	// and functions as `local-ai library`. Administrators only.
	RegisterLibrarySourceRoutes(router, app, appConfig, adminMiddleware)
	repl := localai.ReplicationEndpoints{App: app}
	router.GET("/api/replication", repl.Status, adminMiddleware)
	router.PUT("/api/replication", repl.Configure, adminMiddleware)
	router.POST("/api/replication/run", repl.Run, adminMiddleware)
	router.GET("/api/replication/history", repl.History, adminMiddleware)

	motion := localai.NewMotionEndpoints(app)
	router.POST("/api/motion/sessions", motion.Create)
	router.GET("/api/motion/sessions/:id", motion.Get)
	router.DELETE("/api/motion/sessions/:id", motion.Delete)
	router.GET("/api/motion/sessions/:id/poses", motion.Poses)
	router.POST("/api/motion/sessions/:id/tickets", motion.Ticket)

	// Remotes: a saved address and key of another LocalAI or an
	// OpenAI-compatible or Anthropic endpoint, whose models become entries
	// here. Admin only. They are not part of the model gallery: a server that
	// turns the gallery off can still connect a remote, so these routes stay
	// outside the gallery block. The service writes model configs through the
	// config loader and needs no gallery service. The provider is read for
	// every request: the service is built after the routes exist and is nil
	// when its store could not be opened.
	registerRemoteRoutes(router, app.Remotes, adminMiddleware)
	registerFederationRoutes(router, app.Federation, adminMiddleware)

	// Storage reclaim: what is on disk per category, and a plan or a run of the
	// reclaim. Administrators only. The enforcer exists whatever the gallery
	// setting is, so the routes stay outside the gallery block.
	router.GET("/api/storage", localai.StorageStatusEndpoint(app.Reclaimer()), adminMiddleware)
	router.POST("/api/storage/reclaim", localai.StorageReclaimEndpoint(app.Reclaimer()), adminMiddleware)

	// LocalAI API endpoints
	if !appConfig.DisableGalleryEndpoint {
		// The old server-rendered import and edit pages are gone. Both URLs
		// redirect to the React routes so bookmarks still work.
		router.GET("/import-model", ImportModelRedirect, adminMiddleware)
		router.GET("/models/edit/:name", EditModelRedirect, adminMiddleware)
		modelGalleryEndpointService := localai.CreateModelGalleryEndpointService(appConfig, galleryService, cl)
		router.POST("/models/apply", modelGalleryEndpointService.ApplyModelGalleryEndpoint(), adminMiddleware)
		router.POST("/models/delete/:name", modelGalleryEndpointService.DeleteModelGalleryEndpoint(), adminMiddleware)
		router.POST("/models/simulate", localai.SimulateGalleryEndpoint(appConfig), adminMiddleware)

		router.GET("/models/available", modelGalleryEndpointService.ListModelFromGalleryEndpoint(appConfig.SystemState), adminMiddleware)
		router.GET("/models/galleries", modelGalleryEndpointService.ListModelGalleriesEndpoint(), adminMiddleware)
		router.GET("/models/jobs/:uuid", modelGalleryEndpointService.GetOpStatusEndpoint(), adminMiddleware)
		router.GET("/models/jobs", modelGalleryEndpointService.GetAllStatusEndpoint(), adminMiddleware)

		backendGalleryEndpointService := localai.CreateBackendEndpointService(
			appConfig.BackendGalleries,
			appConfig.SystemState,
			galleryService,
			app.UpgradeChecker())
		router.POST("/backends/apply", backendGalleryEndpointService.ApplyBackendEndpoint(appConfig.SystemState), adminMiddleware, middleware.RequireBackendInstallEnabled(appConfig))
		if lib := app.BackendLibrary(); lib != nil {
			// On a frontend the owner resolves the entry and this node installs
			// it, so the request carries the actor that the owner checks.
			libMws := []echo.MiddlewareFunc{adminMiddleware}
			if app.AddonFrontend() {
				libMws = append(libMws, localai.LibraryActor(app))
			}
			refuseWhileRun := func() error {
				if runs := app.UpgradeRuns(); runs != nil {
					return runs.RefuseIfActive()
				}
				return nil
			}
			router.POST("/backends/library/install", localai.InstallBackendFromLibraryEndpoint(app.LibraryJobs(), galleryService, refuseWhileRun), append(libMws, middleware.RequireBackendInstallEnabled(appConfig))...)
			router.GET("/backends/library/updates", localai.BackendLibraryUpdatesEndpoint(lib), libMws...)
		} else if app.AddonFrontend() {
			refuse := middleware.LibrarySourcesOnOwner()
			router.POST("/backends/library/install", refuse, adminMiddleware)
			router.GET("/backends/library/updates", refuse, adminMiddleware)
		}
		router.POST("/backends/delete/:name", backendGalleryEndpointService.DeleteBackendEndpoint(), adminMiddleware)
		router.GET("/backends", backendGalleryEndpointService.ListBackendsEndpoint(), adminMiddleware)
		router.GET("/backends/available", backendGalleryEndpointService.ListAvailableBackendsEndpoint(appConfig.SystemState, ClusterCapabilityProviderFor(app), ClusterInstalledProviderFor(app)), adminMiddleware)
		router.GET("/backends/known", backendGalleryEndpointService.ListKnownBackendsEndpoint(appConfig.SystemState, ClusterInstalledProviderFor(app)), adminMiddleware)
		router.GET("/backends/galleries", backendGalleryEndpointService.ListBackendGalleriesEndpoint(), adminMiddleware)
		router.GET("/backends/jobs/:uuid", backendGalleryEndpointService.GetOpStatusEndpoint(), adminMiddleware)
		router.GET("/backends/upgrades", backendGalleryEndpointService.GetUpgradesEndpoint(), adminMiddleware)
		router.POST("/backends/upgrades/check", backendGalleryEndpointService.CheckUpgradesEndpoint(), adminMiddleware)
		// Read model and a check that waits. The checker is nil-safe, so a
		// server without one answers with disabled sources.
		router.GET("/backends/updates", localai.BackendUpdatesEndpoint(app.UpgradeChecker()), adminMiddleware)
		router.POST("/backends/updates/check", localai.CheckBackendUpdatesEndpoint(app.UpgradeChecker()), adminMiddleware)
		runDeps := UpgradeRunDepsFor(app)
		// The single upgrade routes start an upgrade run of one item, and
		// keep their answer for existing clients (see BackendUpgradeViaRun).
		router.POST("/backends/upgrade/:name", localai.BackendUpgradeViaRun(runDeps, backendGalleryEndpointService.UpgradeGuard(), backendGalleryEndpointService.UpgradeBackendEndpoint(), localai.APIBackendUpgradeAnswer), adminMiddleware, middleware.RequireBackendInstallEnabled(appConfig))
		// Model updates: the read model and a check that waits. Models never
		// update automatically; the check installs nothing.
		modelUpdates := func() localai.ModelUpdatesProvider {
			if svc := app.ModelUpdates(); svc != nil {
				return svc
			}
			return nil
		}
		router.GET("/api/models/updates", localai.ModelUpdatesEndpoint(modelUpdates), adminMiddleware)
		router.POST("/api/models/updates/check", localai.CheckModelUpdatesEndpoint(modelUpdates), adminMiddleware)
		upgradeDeps := localai.ModelUpgradeDeps{Gallery: galleryService, Upgrader: app.ModelUpgrader, Updates: app.ModelUpdates, Runs: runDeps}
		router.POST("/api/models/upgrade/:name", localai.UpgradeModelEndpoint(upgradeDeps), adminMiddleware)
		router.POST("/api/models/:name/upgrade/retry", localai.RetryModelUpgradeEndpoint(upgradeDeps), adminMiddleware)
		router.POST("/api/models/:name/remove-old", localai.RemoveOldModelVersionEndpoint(upgradeDeps), adminMiddleware)
		router.PUT("/api/models/:name/hold", localai.SetModelHoldEndpoint(upgradeDeps), adminMiddleware)
		// The previous version kept of each backend and model.
		previous := app.PreviousVersions()
		router.GET("/api/previous-versions", localai.ListPreviousVersionsEndpoint(previous), adminMiddleware)
		router.DELETE("/api/previous-versions", localai.DeletePreviousVersionsEndpoint(previous), adminMiddleware)
		router.DELETE("/api/previous-versions/:kind/:name", localai.DeletePreviousVersionEndpoint(previous), adminMiddleware)
		router.POST("/api/previous-versions/:kind/:name/rollback", localai.RollBackEndpoint(previous), adminMiddleware)
		router.POST("/api/backends/release-hold/:name", localai.ReleaseBackendHoldEndpoint(previous), adminMiddleware)
		// Upgrade runs: the server-owned update of several backends, models
		// and add-ons as one run. Administrators only.
		router.POST("/api/updates/runs/preview", localai.PreviewUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.POST("/api/updates/runs", localai.StartUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.GET("/api/updates/runs", localai.ListUpgradeRunsEndpoint(runDeps), adminMiddleware)
		router.GET("/api/updates/runs/:id", localai.GetUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.POST("/api/updates/runs/:id/cancel", localai.CancelUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.POST("/api/updates/runs/:id/items/:key/cancel", localai.CancelUpgradeRunItemEndpoint(runDeps), adminMiddleware)
		router.POST("/api/updates/runs/:id/retry", localai.RetryUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.DELETE("/api/updates/runs/:id", localai.DismissUpgradeRunEndpoint(runDeps), adminMiddleware)
		router.POST("/api/models/updates/dismiss", localai.DismissModelsEndpoint(upgradeDeps), adminMiddleware)
		router.POST("/api/models/:name/adopt", localai.AdoptModelEndpoint(upgradeDeps), adminMiddleware)
		// Custom model import endpoint
		router.POST("/models/import", localai.ImportModelEndpoint(cl, galleryService, appConfig, opcache), adminMiddleware)

		// Fetch one weight file (such as a LoRA adapter) into the models directory.
		router.POST("/api/models/files", localai.InstallModelFileEndpoint(appConfig), adminMiddleware)

		// URI model import endpoint
		router.POST("/models/import-uri", localai.ImportModelURIEndpoint(cl, appConfig, galleryService, opcache), adminMiddleware)

		// Search of remote providers for models to import. Admin only, like
		// the import it feeds: the server makes the outbound requests.
		router.GET("/api/models/search", localai.ModelSearchEndpoint(app.ModelSearch(), cl), adminMiddleware)
		// The sources that can be searched and which of them a person has on.
		// An add-on can provide a source; the choice is per person.
		router.GET("/api/models/search/sources", localai.ModelSearchSourcesEndpoint(app.ModelSearch()), adminMiddleware)
		router.PUT("/api/models/search/sources", localai.ModelSearchSetSourcesEndpoint(app.ModelSearch()), adminMiddleware)
		// What one search result offers, and what it would need in memory.
		// The two make the upstream calls of a repository listing and a
		// GGUF header read; both are cached and rate limited per process.
		router.GET("/api/models/remote/files", localai.RemoteModelFilesEndpoint(remotemodel.Shared(), cl), adminMiddleware)
		router.GET("/api/models/remote/estimate", localai.RemoteModelEstimateEndpoint(remotemodel.Shared()), adminMiddleware)

		// Custom model edit endpoint
		router.POST("/models/edit/:name", localai.EditModelEndpoint(cl, galleryService, appConfig, app.ModelRevisionLifecycle()), adminMiddleware)

		// List model aliases endpoint
		router.GET("/api/aliases", localai.ListAliasesEndpoint(cl), adminMiddleware)

		// Toggle model enable/disable endpoint
		router.PUT("/models/toggle-state/:name/:action", localai.ToggleStateModelEndpoint(cl, galleryService, appConfig, app.ModelRevisionLifecycle()), adminMiddleware)

		// Toggle model pinned status endpoint
		router.PUT("/models/toggle-pinned/:name/:action", localai.TogglePinnedModelEndpoint(cl, appConfig, func() {
			app.SyncPinnedModelsToWatchdog()
		}), adminMiddleware)

		// Reload models endpoint
		router.POST("/models/reload", localai.ReloadModelsEndpoint(cl, appConfig), adminMiddleware)
	}

	detectionHandler := localai.DetectionEndpoint(cl, ml, appConfig)
	router.POST("/v1/detection",
		detectionHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_DETECTION)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.DetectionRequest) }))

	depthHandler := localai.DepthEndpoint(cl, ml, appConfig)
	router.POST("/v1/depth",
		depthHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_DEPTH)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.DepthRequest) }))

	forecastHandler := localai.ForecastEndpoint(cl, ml, appConfig)
	router.POST("/v1/forecast",
		forecastHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_FORECAST)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.ForecastRequest) }))

	// Face recognition endpoints
	faceMw := []echo.MiddlewareFunc{
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_FACE_RECOGNITION)),
	}
	router.POST("/v1/face/verify",
		localai.FaceVerifyEndpoint(cl, ml, appConfig),
		append(faceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.FaceVerifyRequest) }))...)
	router.POST("/v1/face/analyze",
		localai.FaceAnalyzeEndpoint(cl, ml, appConfig),
		append(faceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.FaceAnalyzeRequest) }))...)
	router.POST("/v1/face/embed",
		localai.FaceEmbedEndpoint(cl, ml, appConfig),
		append(faceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.FaceEmbedRequest) }))...)
	router.POST("/v1/face/register",
		localai.FaceRegisterEndpoint(cl, ml, appConfig, app.FaceRegistry()),
		append(faceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.FaceRegisterRequest) }))...)
	router.POST("/v1/face/identify",
		localai.FaceIdentifyEndpoint(cl, ml, appConfig, app.FaceRegistry()),
		append(faceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.FaceIdentifyRequest) }))...)
	// Forget does not load a face model — it only needs the registry.
	router.POST("/v1/face/forget", localai.FaceForgetEndpoint(app.FaceRegistry()))

	// Voice (speaker) recognition endpoints
	voiceMw := []echo.MiddlewareFunc{
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_SPEAKER_RECOGNITION)),
	}
	router.POST("/v1/voice/verify",
		localai.VoiceVerifyEndpoint(cl, ml, appConfig),
		append(voiceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VoiceVerifyRequest) }))...)
	router.POST("/v1/voice/analyze",
		localai.VoiceAnalyzeEndpoint(cl, ml, appConfig),
		append(voiceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VoiceAnalyzeRequest) }))...)
	router.POST("/v1/voice/embed",
		localai.VoiceEmbedEndpoint(cl, ml, appConfig),
		append(voiceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VoiceEmbedRequest) }))...)
	router.POST("/v1/voice/register",
		localai.VoiceRegisterEndpoint(cl, ml, appConfig, app.VoiceRegistry()),
		append(voiceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VoiceRegisterRequest) }))...)
	router.POST("/v1/voice/identify",
		localai.VoiceIdentifyEndpoint(cl, ml, appConfig, app.VoiceRegistry()),
		append(voiceMw, requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VoiceIdentifyRequest) }))...)
	// Forget does not load a voice model — it only needs the registry.
	router.POST("/v1/voice/forget", localai.VoiceForgetEndpoint(app.VoiceRegistry()))

	// Progress of an in-flight cold load. Standard auth plus the user's model
	// allowlist: it explains a 503 the caller just received, so gating it
	// behind admin (or a per-modality feature) would hide the explanation from
	// exactly the client that needs it.
	// Resolved per request, not at registration: distributed services are wired
	// during startup and a snapshot taken here could be nil forever.
	router.GET("/api/models/:id/load-status", localai.ModelLoadStatusEndpoint(cl, app.FailoverManager(), func() nodes.LoadJobStore {
		if d := app.Distributed(); d != nil && d.Registry != nil {
			return d.Registry
		}
		return nil
	}, app.AuthDB))

	// Cancel one load attempt. Admin only. It is deliberately not in the auth
	// RouteFeatureRegistry: that registry meters modality use, and a cancel is
	// management, not inference.
	router.POST("/api/models/:id/load-cancel", localai.ModelLoadCancelEndpoint(cl, func() *nodes.LoadCancelService {
		if d := app.Distributed(); d != nil && d.Registry != nil {
			return &nodes.LoadCancelService{Registry: d.Registry, Stopper: d.Unloader}
		}
		return nil
	}, func(id string) bool {
		_, ok := cl.GetModelConfig(id)
		return ok
	}), adminMiddleware)

	// Failover chains: reads and the event stream use standard auth (any
	// authenticated caller may watch chain health); pin/unpin are admin-only
	// since they override the routing decision for every caller of the chain.
	fm := app.FailoverManager()
	router.GET("/api/failover", localai.ListFailoverChainsEndpoint(fm))
	router.GET("/api/failover/events", localai.FailoverEventsEndpoint(fm))
	router.GET("/api/failover/:chain", localai.GetFailoverChainEndpoint(fm))
	router.POST("/api/failover/:chain/pin", localai.PinFailoverTargetEndpoint(fm), adminMiddleware)
	router.DELETE("/api/failover/:chain/pin", localai.UnpinFailoverTargetEndpoint(fm), adminMiddleware)

	voiceProfiles := app.VoiceProfileStore()
	// Every user with the audio speech feature creates and deletes their own
	// profiles; the handlers apply the ownership rules (voiceprofile.Viewer),
	// and the feature itself is checked by the RouteFeatureRegistry.
	router.GET("/api/voice-profiles", localai.ListVoiceProfilesEndpoint(voiceProfiles))
	router.GET("/api/voice-profiles/:id/audio", localai.ServeVoiceProfileAudioEndpoint(voiceProfiles))
	router.POST("/api/voice-profiles", localai.CreateVoiceProfileEndpoint(voiceProfiles))
	router.DELETE("/api/voice-profiles/:id", localai.DeleteVoiceProfileEndpoint(voiceProfiles))

	ttsHandler := localai.TTSEndpoint(cl, ml, appConfig, voiceProfiles)
	router.POST("/tts",
		ttsHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_TTS)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.TTSRequest) }))

	// audio transform (echo cancellation, noise suppression, voice conversion, etc.)
	audioTransformHandler := localai.AudioTransformEndpoint(cl, ml, appConfig)
	audioTransformMiddleware := []echo.MiddlewareFunc{
		middleware.TraceMiddleware(app),
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_AUDIO_TRANSFORM)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.AudioTransformRequest) }),
	}
	router.POST("/audio/transformations", audioTransformHandler, audioTransformMiddleware...)
	router.POST("/audio/transform", audioTransformHandler, audioTransformMiddleware...)

	// audio transform streaming WS (sits before the request-extractor pipeline —
	// the upgrade is handled by the endpoint itself).
	router.GET("/audio/transformations/stream",
		localai.AudioTransformStreamEndpoint(app),
		middleware.TraceMiddleware(app))

	vadHandler := localai.VADEndpoint(cl, ml, appConfig)
	vadNodeHeader := middleware.ExposeNodeHeader(appConfig)
	router.POST("/vad",
		vadHandler,
		vadNodeHeader,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_VAD)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VADRequest) }))
	router.POST("/v1/vad",
		vadHandler,
		vadNodeHeader,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_VAD)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VADRequest) }))

	// Stores
	router.POST("/stores/set", localai.StoresSetEndpoint(ml, cl, appConfig))
	router.POST("/stores/delete", localai.StoresDeleteEndpoint(ml, cl, appConfig))
	router.POST("/stores/get", localai.StoresGetEndpoint(ml, cl, appConfig))
	router.POST("/stores/find", localai.StoresFindEndpoint(ml, cl, appConfig))

	if !appConfig.DisableMetrics {
		router.GET("/metrics", localai.LocalAIMetricsEndpoint(), adminMiddleware)
	}

	videoHandler := localai.VideoEndpoint(cl, ml, appConfig)
	router.POST("/video",
		videoHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_VIDEO)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.VideoRequest) }))

	model3dHandler := localai.Model3DEndpoint(cl, ml, appConfig)
	router.POST("/3d/animate",
		localai.Model3DAnimationEndpoint(ml, appConfig),
		middleware.UsageMiddleware(app.StatsRecorder(), app.FallbackUser()),
		echomiddleware.BodyLimit("45M"),
		middleware.TraceMiddleware(app),
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_3D_ANIMATION)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.Model3DAnimationRequest) }))
	router.POST("/3d/generations",
		model3dHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_3D)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.Model3DRequest) }))
	router.POST("/3d/remesh",
		localai.Model3DRemeshEndpoint(ml, appConfig),
		echomiddleware.BodyLimit("513M"),
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_3D)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.Model3DRemeshRequest) }))

	// Backend Statistics Module
	// TODO: Should these use standard middlewares? Refactor later, they are extremely simple.
	backendMonitorService := monitoring.NewBackendMonitorService(ml, cl, appConfig) // Split out for now
	router.GET("/backend/monitor", localai.BackendMonitorEndpoint(backendMonitorService), adminMiddleware)
	router.POST("/backend/shutdown", localai.BackendShutdownEndpoint(backendMonitorService), adminMiddleware)
	// /backend/load is the inverse of /backend/shutdown: pre-load a model (or all
	// of a realtime pipeline's sub-models) into memory so clients can drive
	// warm-up explicitly instead of paying the cold-start cost on first use.
	router.POST("/backend/load", localai.LoadModelEndpoint(cl, ml, appConfig, app.FailoverManager()), adminMiddleware)
	// The v1/* urls are exactly the same as above - makes local e2e testing easier if they are registered.
	router.GET("/v1/backend/monitor", localai.BackendMonitorEndpoint(backendMonitorService), adminMiddleware)
	router.POST("/v1/backend/shutdown", localai.BackendShutdownEndpoint(backendMonitorService), adminMiddleware)
	router.POST("/v1/backend/load", localai.LoadModelEndpoint(cl, ml, appConfig, app.FailoverManager()), adminMiddleware)

	// Traces and backend logs (monitoring)
	router.GET("/api/traces", localai.GetAPITracesEndpoint(), adminMiddleware)
	// Registered before /:id so "summary" is not captured as a trace ID.
	router.GET("/api/traces/summary", localai.GetAPITracesSummaryEndpoint(), adminMiddleware)
	router.GET("/api/traces/:id", localai.GetAPITraceEndpoint(), adminMiddleware)
	router.POST("/api/traces/clear", localai.ClearAPITracesEndpoint(), adminMiddleware)
	router.GET("/api/backend-traces", localai.GetBackendTracesEndpoint(), adminMiddleware)
	router.GET("/api/backend-traces/:id", localai.GetBackendTraceEndpoint(), adminMiddleware)
	router.POST("/api/backend-traces/clear", localai.ClearBackendTracesEndpoint(), adminMiddleware)
	// The logs of the backends that this process started. A distributed
	// frontend serves them too: with local_inference set to auto it can run a
	// model itself. The logs of a worker are on the node routes.
	router.GET("/api/backend-logs", localai.ListBackendLogsEndpoint(ml), adminMiddleware)
	router.GET("/api/backend-logs/:modelId", localai.GetBackendLogsEndpoint(ml), adminMiddleware)
	router.POST("/api/backend-logs/:modelId/clear", localai.ClearBackendLogsEndpoint(ml), adminMiddleware)
	router.GET("/ws/backend-logs/:modelId", localai.BackendLogsWebSocketEndpoint(ml), adminMiddleware)

	// How the last load of each model ended, here and on the workers.
	router.GET("/api/load-outcomes", localai.ListLoadOutcomesEndpoint(app.LoadOutcomes(), loadOutcomeScope(cl, ml, app)), adminMiddleware)
	router.POST("/api/load-outcomes/dismiss", localai.DismissLoadOutcomeEndpoint(app.LoadOutcomes()), adminMiddleware)

	// The processes of the backends, here and on the workers, and how they ended.
	runScope := loadOutcomeScope(cl, ml, app)
	var runRegistry localai.BackendRunRegistry
	if registry := app.WorkerRegistry(); registry != nil {
		runRegistry = registry
	}
	router.GET("/api/backend-runs", localai.ListBackendRunsEndpoint(ml.BackendLogs(), runScope.ModelExists, runRegistry), adminMiddleware)
	router.POST("/api/backend-runs/dismiss", localai.DismissBackendRunEndpoint(ml.BackendLogs(), runRegistry), adminMiddleware)

	// Score (logprob over candidate continuations) — admin-only smoke-test
	// surface for the gRPC Score primitive. Production consumers should
	// use application.ScorerFactory() directly rather than HTTP.
	router.POST("/api/score", localai.ScoreEndpoint(cl, ml, appConfig, app.FailoverManager()), adminMiddleware)

	router.GET("/version", func(c echo.Context) error {
		return c.JSON(200, struct {
			Version string `json:"version"`
		}{Version: internal.PrintableVersion()})
	})

	// Agent discovery endpoint
	router.GET("/.well-known/localai.json", func(c echo.Context) error {
		monitoringRoutes := discoveryMonitoringRoutes(appConfig.Distributed.Enabled)
		return c.JSON(200, map[string]any{
			"version": internal.PrintableVersion(),
			// Flat endpoint list for backwards compatibility
			"endpoints": map[string]any{
				"models":              "/v1/models",
				"models_capabilities": "/v1/models/capabilities",
				"chat_completions":    "/v1/chat/completions",
				"completions":         "/v1/completions",
				"embeddings":          "/v1/embeddings",
				"config_metadata":     "/api/models/config-metadata",
				"config_json":         "/api/models/config-json/:name",
				"config_patch":        "/api/models/config-json/:name",
				"autocomplete":        "/api/models/config-metadata/autocomplete/:provider",
				"vram_estimate":       "/api/models/vram-estimate",
				"model_storage":       "/api/models/storage",
				"model_load_status":   "/api/models/:id/load-status",
				"model_load_cancel":   "/api/models/:id/load-cancel",
				"tts":                 "/tts",
				"tts_voices":          "/v1/audio/voices",
				"voice_profiles":      "/api/voice-profiles",
				"transcription":       "/v1/audio/transcriptions",
				"image_generation":    "/v1/images/generations",
				"swagger":             "/swagger/index.html",
				"instructions":        "/api/instructions",
			},
			// Categorized endpoint groups for structured discovery
			"endpoint_groups": map[string]any{
				"openai_compatible": map[string]string{
					"models":               "/v1/models",
					"models_capabilities":  "/v1/models/capabilities",
					"chat_completions":     "/v1/chat/completions",
					"completions":          "/v1/completions",
					"embeddings":           "/v1/embeddings",
					"transcription":        "/v1/audio/transcriptions",
					"diarization":          "/v1/audio/diarization",
					"sound_classification": "/v1/audio/classification",
					"tts_voices":           "/v1/audio/voices",
					"image_generation":     "/v1/images/generations",
				},
				"config_management": map[string]string{
					"config_metadata": "/api/models/config-metadata",
					"config_json":     "/api/models/config-json/:name",
					"config_patch":    "/api/models/config-json/:name",
					"autocomplete":    "/api/models/config-metadata/autocomplete/:provider",
					"vram_estimate":   "/api/models/vram-estimate",
				},
				"model_management": map[string]string{
					"list_gallery": "/models/available",
					"storage":      "/api/models/storage",
					"install":      "/models/apply",
					"delete":       "/models/delete/:name",
					"edit":         "/models/edit/:name",
					"import":       "/models/import",
					"reload":       "/models/reload",
					"list_aliases": "/api/aliases",
					"load_status":  "/api/models/:id/load-status",
					"load_cancel":  "/api/models/:id/load-cancel",
				},
				// #nosec G101 -- route paths, not credentials.
				"ai_functions": map[string]string{
					"tts":            "/tts",
					"tts_voices":     "/v1/audio/voices",
					"voice_profiles": "/api/voice-profiles",
					"vad":            "/vad",
					"video":          "/video",
					"3d_generation":  "/3d/generations",
					"detection":      "/v1/detection",
					"tokenize":       "/v1/tokenize",
					"detokenize":     "/v1/detokenize",
					"slots_save":     "/v1/slots/save",
					"slots_restore":  "/v1/slots/restore",
				},
				"monitoring": monitoringRoutes,
				"mcp": map[string]string{
					"chat_completions": "/v1/mcp/chat/completions",
					"servers":          "/v1/mcp/servers/:model",
					"prompts":          "/v1/mcp/prompts/:model",
					"resources":        "/v1/mcp/resources/:model",
				},
				"p2p": map[string]string{
					"status":        "/api/p2p/status",
					"invites":       "/api/p2p/invites",
					"devices":       "/api/p2p/devices",
					"relays":        "/api/p2p/relays",
					"split_workers": "/api/p2p/split-workers",
					"groups":        "/api/p2p/groups",
				},
				"settings": map[string]string{
					"get":    "/api/settings",
					"update": "/api/settings",
				},
				"stores": map[string]string{
					"set":    "/stores/set",
					"get":    "/stores/get",
					"find":   "/stores/find",
					"delete": "/stores/delete",
				},
				"chats": map[string]string{
					"conversations": "/api/chats",
					"agents":        "/api/chats/agents",
					"triggers":      "/api/chats/triggers",
					"connectors":    "/api/chats/connectors",
				},
				"agent_jobs": map[string]string{
					"tasks":   "/api/agent/tasks",
					"jobs":    "/api/agent/jobs",
					"execute": "/api/agent/jobs/execute",
				},
				"collections": map[string]string{
					"collections": "/api/collections",
				},
				"docs": map[string]string{
					"swagger":      "/swagger/index.html",
					"instructions": "/api/instructions",
				},
			},
			"capabilities": map[string]bool{
				"config_metadata": true,
				"replication":     app != nil && app.Replication() != nil,
				"config_patch":    true,
				"vram_estimate":   true,
				"model_storage":   true,
				"backend_install": !appConfig.DisableBackendInstall,
				"mcp":             !appConfig.DisableMCP,
				"p2p":             app != nil && app.P2PEnabled(),
				"tracing":         true,
				"chats":           app != nil && app.StudioService() != nil,
				"agent_jobs":      app != nil && app.StudioJobs() != nil,
				"collections":     appConfig.Collections.Enabled,
				"voice_profiles":  true,
				"tts_voices":      true,
			},
		})
	})

	// API instructions for agent discovery (no auth — agents should discover these without credentials)
	router.GET("/api/instructions", localai.ListAPIInstructionsEndpoint())
	router.GET("/api/instructions/:name", localai.GetAPIInstructionEndpoint())

	RegisterFeatureRoutes(router, appConfig, app)

	router.GET("/system", localai.SystemInformations(cl, ml, appConfig, monitoring.NewLocalProcessSampler(), func(ctx context.Context) ([]nodes.NodeModel, error) {
		// Resolved per request: distributed services are wired during startup.
		if d := app.Distributed(); d != nil && d.Registry != nil {
			return d.Registry.ListAllLoadedModels(ctx)
		}
		return nil, nil
	}), adminMiddleware)

	// misc
	tokenizeHandler := localai.TokenizeEndpoint(cl, ml, appConfig)
	router.POST("/v1/tokenize",
		tokenizeHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_TOKENIZE)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.TokenizeRequest) }))

	detokenizeHandler := localai.DetokenizeEndpoint(cl, ml, appConfig)
	router.POST("/v1/detokenize",
		detokenizeHandler,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_TOKENIZE)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.DetokenizeRequest) }))

	// Slot prompt-cache save and restore (llama-cpp). Admin only: it writes
	// files on the host that runs the backend.
	router.POST("/v1/slots/save",
		localai.SlotCacheSaveEndpoint(ml, appConfig),
		adminMiddleware,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_CHAT)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.SlotCacheRequest) }))
	router.POST("/v1/slots/restore",
		localai.SlotCacheRestoreEndpoint(ml, appConfig),
		adminMiddleware,
		requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_CHAT)),
		requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.SlotCacheRequest) }))

	// MCP endpoint - supports both streaming and non-streaming modes
	// Note: streaming mode is NOT compatible with the OpenAI apis. We have a set which streams more states.
	if evaluator != nil && !appConfig.DisableMCP {
		chatCompressor := compressionservice.New(
			compressionservice.CounterFunc(tokens.CountMessages),
			compressionservice.NewInferenceSummarizer(cl, ml, appConfig, app.FailoverManager()),
		)
		var agentControl mcpTools.AgentControl
		if d := app.Distributed(); d != nil {
			agentControl = d.AgentControl
		}
		mcpStreamHandler := localai.MCPEndpoint(cl, ml, evaluator, appConfig, agentControl, chatCompressor)
		mcpStreamMiddleware := []echo.MiddlewareFunc{
			requestExtractor.BuildFilteredFirstAvailableDefaultModel(config.BuildUsecaseFilterFn(config.FLAG_CHAT)),
			requestExtractor.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }),
			func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					if err := requestExtractor.SetOpenAIRequest(c); err != nil {
						return err
					}
					return next(c)
				}
			},
			pii.RequestMiddleware(app.PIIRedactor(), app.PIIEvents(), piiadapter.OpenAI(), app.FallbackUser(), pii.WithNERResolver(app.PIINERResolver()), pii.WithPolicyResolver(app.PIIPolicyResolver())),
		}
		router.POST("/v1/mcp/chat/completions", mcpStreamHandler, mcpStreamMiddleware...)
		router.POST("/mcp/v1/chat/completions", mcpStreamHandler, mcpStreamMiddleware...)
		router.POST("/mcp/chat/completions", mcpStreamHandler, mcpStreamMiddleware...)

		// MCP server listing endpoint
		router.GET("/v1/mcp/servers/:model", localai.MCPServersEndpoint(cl, appConfig, agentControl), mcpMw)

		// MCP prompts endpoints
		router.GET("/v1/mcp/prompts/:model", localai.MCPPromptsEndpoint(cl, appConfig), mcpMw)
		router.POST("/v1/mcp/prompts/:model/:prompt", localai.MCPGetPromptEndpoint(cl, appConfig), mcpMw)

		// MCP resources endpoints
		router.GET("/v1/mcp/resources/:model", localai.MCPResourcesEndpoint(cl, appConfig), mcpMw)
		router.POST("/v1/mcp/resources/:model/read", localai.MCPReadResourceEndpoint(cl, appConfig), mcpMw)

		// CORS proxy for client-side MCP connections
		router.GET("/api/cors-proxy", localai.CORSProxyEndpoint(appConfig), mcpMw)
		router.POST("/api/cors-proxy", localai.CORSProxyEndpoint(appConfig), mcpMw)
		router.OPTIONS("/api/cors-proxy", localai.CORSProxyOptionsEndpoint())
	}
}

// registerRemoteRoutes mounts the eight remote routes, each behind
// adminMiddleware.
func registerRemoteRoutes(router *echo.Echo, get localai.RemotesProvider, adminMiddleware echo.MiddlewareFunc) {
	router.POST("/api/remotes/test", localai.CheckRemoteEndpoint(get), adminMiddleware)
	router.POST("/api/remotes", localai.CreateRemoteEndpoint(get), adminMiddleware)
	router.GET("/api/remotes", localai.ListRemotesEndpoint(get), adminMiddleware)
	router.GET("/api/remotes/:id", localai.GetRemoteEndpoint(get), adminMiddleware)
	router.PATCH("/api/remotes/:id", localai.UpdateRemoteEndpoint(get), adminMiddleware)
	router.DELETE("/api/remotes/:id", localai.DeleteRemoteEndpoint(get), adminMiddleware)
	router.POST("/api/remotes/:id/refresh", localai.RefreshRemoteEndpoint(get), adminMiddleware)
	router.POST("/api/remotes/:id/adopt", localai.AdoptRemoteModelsEndpoint(get), adminMiddleware)
}

// registerFederationRoutes mounts the six federation routes, each behind
// adminMiddleware.
func registerFederationRoutes(router *echo.Echo, get localai.FederationProvider, adminMiddleware echo.MiddlewareFunc) {
	router.GET("/api/federation", localai.GetFederationEndpoint(get), adminMiddleware)
	router.POST("/api/federation/groups", localai.CreateFederationGroupEndpoint(get), adminMiddleware)
	router.GET("/api/federation/groups/:name", localai.GetFederationGroupEndpoint(get), adminMiddleware)
	router.PATCH("/api/federation/groups/:name", localai.UpdateFederationGroupEndpoint(get), adminMiddleware)
	router.DELETE("/api/federation/groups/:name", localai.DeleteFederationGroupEndpoint(get), adminMiddleware)
	router.POST("/api/federation/groups/:name/drain", localai.DrainFederationMemberEndpoint(get), adminMiddleware)
}

// UpgradeRunDepsFor wires the upgrade run routes to the service of app. The
// service is read at each request; a nil app or service answers unavailable
// (and the single upgrade routes keep their direct path).
func UpgradeRunDepsFor(app *application.Application) localai.UpgradeRunDeps {
	if app == nil {
		return localai.UpgradeRunDeps{}
	}
	return localai.UpgradeRunDeps{
		Runs: app.UpgradeRuns,
		Principal: func(c echo.Context) string {
			return addonendpoints.RunPrincipal(c, app.AuthDB(), app.AddonOwnershipMode())
		},
	}
}

// discoveryMonitoringRoutes lists the monitoring routes of the discovery
// document. The logs of the backends of this process are on every instance.
// A distributed frontend also has the logs of its workers.
func discoveryMonitoringRoutes(distributed bool) map[string]string {
	routes := map[string]string{
		"metrics":              "/metrics",
		"backend_monitor":      "/backend/monitor",
		"backend_shutdown":     "/backend/shutdown",
		"backend_load":         "/backend/load",
		"system":               "/system",
		"version":              "/version",
		"traces":               "/api/traces",
		"traces_summary":       "/api/traces/summary",
		"trace":                "/api/traces/:id",
		"traces_clear":         "/api/traces/clear",
		"backend_traces":       "/api/backend-traces",
		"backend_trace":        "/api/backend-traces/:id",
		"backend_traces_clear": "/api/backend-traces/clear",
		"load_outcomes":        "/api/load-outcomes",
		"load_outcome_dismiss": "/api/load-outcomes/dismiss",
		"backend_runs":         "/api/backend-runs",
		"backend_run_dismiss":  "/api/backend-runs/dismiss",
		"backend_logs":         "/api/backend-logs",
		"backend_logs_model":   "/api/backend-logs/:modelId",
		"backend_logs_clear":   "/api/backend-logs/:modelId/clear",
		"backend_logs_ws":      "/ws/backend-logs/:modelId",
	}
	if distributed {
		routes["node_backend_logs"] = "/api/nodes/:id/backend-logs"
		routes["node_backend_logs_model"] = "/api/nodes/:id/backend-logs/:modelId"
		routes["node_backend_logs_last_known"] = "/api/nodes/:id/backend-logs/:modelId/last-known"
		routes["node_backend_logs_ws"] = "/ws/nodes/:id/backend-logs/:modelId"
	}
	return routes
}
