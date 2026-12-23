package routes

import "os"

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	corebackend "github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/changeorigin"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/enginesettings/builtin"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

const (
	nameSortFieldName       = "name"
	repositorySortFieldName = "repository"
	licenseSortFieldName    = "license"
	statusSortFieldName     = "status"
	ascSortOrder            = "asc"
	multimodalFilterKey     = "multimodal"
	voiceCloningCapability  = "voice_cloning"
)

// usecaseFilters maps UI filter keys to ModelConfigUsecase flags for
// capability-based gallery filtering.
var usecaseFilters = map[string]config.ModelConfigUsecase{
	config.UsecaseMotion:              config.FLAG_MOTION,
	config.UsecaseChat:                config.FLAG_CHAT,
	config.UsecaseImage:               config.FLAG_IMAGE,
	config.UsecaseVideo:               config.FLAG_VIDEO,
	config.Usecase3D:                  config.FLAG_3D,
	config.Usecase3DAnimation:         config.FLAG_3D_ANIMATION,
	config.UsecaseVision:              config.FLAG_VISION,
	config.UsecaseTTS:                 config.FLAG_TTS,
	config.UsecaseTranscript:          config.FLAG_TRANSCRIPT,
	config.UsecaseSoundGeneration:     config.FLAG_SOUND_GENERATION,
	config.UsecaseEmbeddings:          config.FLAG_EMBEDDINGS,
	config.UsecaseRerank:              config.FLAG_RERANK,
	config.UsecaseDetection:           config.FLAG_DETECTION,
	config.UsecaseForecast:            config.FLAG_FORECAST,
	config.UsecaseVAD:                 config.FLAG_VAD,
	config.UsecaseAudioTransform:      config.FLAG_AUDIO_TRANSFORM,
	config.UsecaseDiarization:         config.FLAG_DIARIZATION,
	config.UsecaseSoundClassification: config.FLAG_SOUND_CLASSIFICATION,
	config.UsecaseRealtimeAudio:       config.FLAG_REALTIME_AUDIO,
	config.UsecaseTokenClassify:       config.FLAG_TOKEN_CLASSIFY,
}

// parseContextSizes parses a comma-separated list of context sizes from a query param.
// Returns a default of [config.DefaultEstimateContextSize] if the param is empty or unparseable.
func parseContextSizes(raw string) []uint32 {
	if raw == "" {
		return []uint32{config.DefaultEstimateContextSize}
	}
	var sizes []uint32
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if v, err := strconv.ParseUint(s, 10, 32); err == nil && v > 0 {
			sizes = append(sizes, uint32(v))
		}
	}
	if len(sizes) == 0 {
		return []uint32{config.DefaultEstimateContextSize}
	}
	return sizes
}

// warningsOrEmpty is the list of gallery sources that could not be read, as an
// empty list rather than null when every source was read.
func warningsOrEmpty(f []gallery.SourceFailure) []gallery.SourceFailure {
	if f == nil {
		return []gallery.SourceFailure{}
	}
	return f
}

// getDirectorySize calculates the total size of files in a directory
// metaParentOf returns the name of the auto-resolving (meta) backend that
// declares `name` as one of its hardware-specific variants in its
// CapabilitiesMap, or "" if there is no such parent. The install picker uses
// this to render hints like "CPU build of llama-cpp" without re-walking the
// whole gallery on the client side.
func metaParentOf(name string, backends gallery.GalleryElements[*gallery.GalleryBackend]) string {
	for _, b := range backends {
		if !b.IsMeta() {
			continue
		}
		for _, concreteName := range b.CapabilitiesMap {
			if concreteName == name {
				return b.Name
			}
		}
	}
	return ""
}

func getDirectorySize(path string) (int64, error) {
	var totalSize int64
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !info.IsDir() {
			totalSize += info.Size()
		}
	}
	return totalSize, nil
}

// RegisterUIAPIRoutes registers JSON API routes for the web UI
func RegisterUIAPIRoutes(app *echo.Echo, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, galleryService *galleryop.GalleryService, opcache *galleryop.OpCache, applicationInstance *application.Application, adminMiddleware echo.MiddlewareFunc) {

	// Both are nil in single-node mode, which leaves every surface below
	// sizing models against the local host exactly as it always has. In
	// distributed mode the models run on the workers, so "how big a model fits"
	// and "which hardware can run it" are questions about them, not about this
	// usually GPU-less controller.
	clusterMemory := ClusterMemoryProviderFor(applicationInstance)
	clusterCapabilities := ClusterCapabilityProviderFor(applicationInstance)

	// Operations API - Get all current operations (models + backends)
	app.GET("/api/operations", func(c echo.Context) error {
		processingData, taskTypes := opcache.GetStatus()

		operations := []map[string]any{}
		for galleryID, jobID := range processingData {
			taskType := "installation"
			if tt, ok := taskTypes[galleryID]; ok {
				taskType = tt
			}

			status := galleryService.GetStatus(jobID)
			progress := 0
			isDeletion := false
			isQueued := false
			isCancellable := false
			message := ""
			phase := ""
			currentBytes := int64(0)
			totalBytes := int64(0)

			if status != nil {
				// Skip successfully completed operations
				if status.Processed && !status.Cancelled && status.Error == nil {
					continue
				}
				// Skip cancelled operations that are processed (they're done, no need to show)
				if status.Processed && status.Cancelled {
					continue
				}

				progress = int(status.Progress)
				isDeletion = status.Deletion
				if status.Upgrade {
					taskType = galleryop.TaskUpgrade
				}
				if status.Rollback {
					taskType = galleryop.TaskRollback
				}
				// Admission publishes a "queued" status before the op reaches
				// the worker, so a queued op HAS a status: the phase is the
				// only truthful signal. Reading "queued" off a missing status
				// instead (what this used to do) made the state unreachable,
				// and every queued operation rendered as if it were already
				// installing.
				isQueued = status.IsQueued()
				isCancellable = status.Cancellable
				message = status.Message
				phase = status.Phase
				currentBytes = status.CurrentBytes
				totalBytes = status.TotalBytes
				if isDeletion {
					taskType = "deletion"
				}
			} else {
				// No status at all: an op hydrated from the store or replicated
				// from a peer whose outcome this replica never held. It has not
				// been observed running, so it is reported as waiting.
				isQueued = true
				isCancellable = true
				message = "Operation queued"
			}

			// An add-on install of the install queue: its key names the add-on.
			addonID, isAddon := galleryop.ParseAddonOpKey(galleryID)
			// A plugin install or update: its key names the plugin
			// (name@marketplace).
			pluginID, isPlugin := galleryop.ParsePluginOpKey(galleryID)

			// Determine if it's a model or backend
			// First check if it was explicitly marked as a backend operation
			isBackend := opcache.IsBackendOp(galleryID)
			// If not explicitly marked, check if it matches a known backend from the gallery.
			// Unfiltered on purpose: this only classifies an operation as
			// backend-vs-model, and a GPU-only backend installed on a worker is
			// still a backend op even when this host cannot run it. The
			// capability-filtered listing misclassified those as model ops.
			if !isBackend && !isAddon && !isPlugin {
				backends, _, _ := gallery.AvailableBackendsUnfiltered(appConfig.BackendGalleries, appConfig.SystemState)
				for _, b := range backends {
					backendID := fmt.Sprintf("%s@%s", b.Gallery.Name, b.Name)
					if backendID == galleryID || b.Name == galleryID {
						isBackend = true
						break
					}
				}
			}

			// Node-scoped backend ops (from /api/nodes/:id/backends/install)
			// carry the nodeID inside the opcache key as "node:<nodeID>:<backend>".
			// Pull it back out so the operations panel can label which node the
			// install is targeting, and so the display name is just the backend
			// slug instead of the full prefixed key.
			scopedNodeID := ""
			if nodeID, backend, ok := galleryop.ParseNodeScopedKey(galleryID); ok {
				scopedNodeID = nodeID
				galleryID = backend
			}

			// Extract display name (remove repo prefix if exists)
			displayName := galleryID
			if isAddon {
				displayName = addonID
			} else if isPlugin {
				displayName = pluginID
			} else if strings.Contains(galleryID, "@") {
				parts := strings.Split(galleryID, "@")
				if len(parts) > 1 {
					displayName = parts[1]
				}
			}

			// No isCancelled field: a cancellation is terminal and removes the
			// operation from this list before the next poll (CancelOperation
			// marks the status Processed, GetStatus evicts it and the cancel
			// handler deletes it), so nothing here could ever report one. The
			// cancelled outcome is reported by /api/operations/history.
			opData := map[string]any{
				"id":          galleryID,
				"name":        displayName,
				"fullName":    galleryID,
				"jobID":       jobID,
				"progress":    progress,
				"taskType":    taskType,
				"isDeletion":  isDeletion,
				"isBackend":   isBackend,
				"isAddon":     isAddon,
				"isPlugin":    isPlugin,
				"isQueued":    isQueued,
				"cancellable": isCancellable,
				"pausable":    isCancellable && status != nil && status.Pausable,
				"message":     message,
			}
			// Only attach nodeID when this op was node-scoped: an empty string
			// would mislead the UI into rendering a node attribution that never
			// existed in the first place.
			if scopedNodeID != "" {
				opData["nodeID"] = scopedNodeID
			}
			if phase != "" {
				opData["phase"] = phase
			}
			if currentBytes > 0 {
				opData["currentBytes"] = currentBytes
			}
			if totalBytes > 0 {
				opData["totalBytes"] = totalBytes
			}
			// The file a download is on, for a model with several files: its
			// name (not the server path the downloader writes to) and its
			// place, "file 2 of 3". fileCount is absent when the operation
			// does not know its files ahead.
			if status != nil && !status.Processed && !isQueued && status.FileName != "" {
				opData["fileName"] = strings.TrimSuffix(filepath.Base(status.FileName), ".partial")
				if status.FileIndex > 0 {
					opData["fileIndex"] = status.FileIndex
				}
				if status.FileCount > 0 {
					opData["fileCount"] = status.FileCount
				}
			}
			// What the operation noted without failing, such as a GGUF scan
			// finding: the UI shows it as a warning on the card.
			if status != nil && len(status.Warnings) > 0 {
				opData["warnings"] = status.Warnings
			}
			if status != nil && status.Error != nil {
				opData["error"] = status.Error.Error()
				if isAddon && galleryop.IsAddonAttention(status.Error) {
					// The install waits for a new review of its host access.
					opData["needsApproval"] = true
				}
				// A backend upgrade that put the previous build back, with
				// its code: the Changes page says "Rolled back", as the row
				// of the run that ran it does.
				if status.RolledBack {
					opData["rolledBack"] = true
				}
				if status.ErrorKey != "" {
					opData["errorKey"] = status.ErrorKey
				}
				if status.StorageLimit != nil {
					opData["storageLimit"] = status.StorageLimit
				}
			}
			// Expose the per-node breakdown when the Phase 4 progress sink
			// has populated OpStatus.Nodes (distributed backend installs).
			// We sort by node_name for stable UI rendering across polls;
			// the underlying slice is order-dependent on UpdateNodeProgress
			// arrival order, which the UI must not depend on. Single-node
			// ops and model installs leave Nodes empty so this block emits
			// no key, preserving the legacy payload shape.
			if status != nil && len(status.Nodes) > 0 {
				nodes := make([]map[string]any, 0, len(status.Nodes))
				for _, n := range status.Nodes {
					entry := map[string]any{
						"node_id":    n.NodeID,
						"node_name":  n.NodeName,
						"status":     n.Status,
						"percentage": n.Percentage,
					}
					if n.FileName != "" {
						entry["file_name"] = n.FileName
					}
					if n.Current != "" {
						entry["current"] = n.Current
					}
					if n.Total != "" {
						entry["total"] = n.Total
					}
					if n.Phase != "" {
						entry["phase"] = n.Phase
					}
					if n.Error != "" {
						entry["error"] = n.Error
					}
					nodes = append(nodes, entry)
				}
				sort.SliceStable(nodes, func(i, j int) bool {
					return fmt.Sprintf("%v", nodes[i]["node_name"]) < fmt.Sprintf("%v", nodes[j]["node_name"])
				})
				opData["nodes"] = nodes
			}
			operations = append(operations, opData)
		}

		// Merge durable staging jobs with this replica's fresher tracker snapshot.
		if d := applicationInstance.Distributed(); d != nil {
			stagingOperations := map[string]map[string]any{}
			trackerStatuses := map[string]nodes.StagingStatus{}
			if d.Router != nil {
				trackerStatuses = d.Router.StagingTracker().GetAll()
			}
			for modelID, status := range trackerStatuses {
				stagingOperations[modelID] = map[string]any{
					"id":           "staging:" + modelID,
					"name":         modelID,
					"fullName":     modelID,
					"jobID":        "staging:" + modelID,
					"progress":     int(status.Progress),
					"taskType":     "staging",
					"isDeletion":   false,
					"isBackend":    false,
					"isQueued":     false,
					"cancellable":  false,
					"message":      status.Message,
					"nodeName":     status.NodeName,
					"currentBytes": status.BytesSent,
					"totalBytes":   status.TotalBytes,
				}
			}

			if d.Registry != nil {
				jobs, err := d.Registry.ListActiveLoadJobs(c.Request().Context())
				if err != nil {
					xlog.Warn("Failed to list durable model load jobs", "error", err)
				} else {
					shownJobs := map[string]*nodes.ModelLoadJob{}
					for i := range jobs {
						job := &jobs[i]
						if job.State != nodes.LoadJobStateStaging {
							continue
						}
						// A model can stage onto several nodes at once, one
						// job per node. Show the one furthest along, so the
						// operation keeps its one-per-model shape.
						if prev, ok := shownJobs[job.TrackingKey]; ok && prev.Progress() >= job.Progress() {
							continue
						}
						shownJobs[job.TrackingKey] = job
						op := map[string]any{
							"id":           "staging:" + job.TrackingKey,
							"name":         job.TrackingKey,
							"fullName":     job.TrackingKey,
							"jobID":        "staging:" + job.TrackingKey,
							"progress":     int(job.Progress()),
							"taskType":     "staging",
							"isDeletion":   false,
							"isBackend":    false,
							"isQueued":     false,
							"cancellable":  false,
							"message":      "",
							"nodeID":       job.NodeID,
							"nodeName":     job.NodeName,
							"phase":        job.State,
							"currentBytes": job.BytesSent,
							"totalBytes":   job.TotalBytes,
						}
						if status, ok := trackerStatuses[job.TrackingKey]; ok {
							op["nodeName"] = status.NodeName
							op["message"] = status.Message
							op["progress"] = int(status.Progress)
							op["currentBytes"] = status.BytesSent
							op["totalBytes"] = status.TotalBytes
						}
						stagingOperations[job.TrackingKey] = op
					}
				}
			}

			for _, operation := range stagingOperations {
				operations = append(operations, operation)
			}
		}

		// Sort operations by progress (ascending), then by ID for stable display order
		slices.SortFunc(operations, func(a, b map[string]any) int {
			progressA := a["progress"].(int)
			progressB := b["progress"].(int)

			// Primary sort by progress
			if progressA != progressB {
				return cmp.Compare(progressA, progressB)
			}

			// Secondary sort by ID for stability when progress is the same
			return cmp.Compare(a["id"].(string), b["id"].(string))
		})

		// The paused installs have a list of their own: they do not run, and a
		// client that knows only the operations must not wait for them.
		paused, err := galleryService.PausedOperations()
		if err != nil {
			xlog.Warn("Could not list the paused installs", "error", err)
		}
		res := map[string]any{"operations": operations}
		if len(paused) > 0 {
			res["paused"] = paused
		}
		return c.JSON(200, res)
	}, adminMiddleware)

	// Cancel operation endpoint (admin only)
	app.POST("/api/operations/:jobID/cancel", func(c echo.Context) error {
		jobID := c.Param("jobID")
		xlog.Debug("API request to cancel operation", "jobID", jobID)

		// A paused install does not run: it only leaves the paused list.
		err := galleryService.DropPaused(jobID)
		if errors.Is(err, distributed.ErrChangeNotPaused) {
			err = galleryService.CancelOperation(jobID)
		}
		if err != nil {
			xlog.Error("Failed to cancel operation", "error", err, "jobID", jobID)
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": err.Error(),
			})
		}

		// Clean up opcache for cancelled operation
		opcache.DeleteUUID(jobID)

		return c.JSON(200, map[string]any{
			"success": true,
			"message": "Operation cancelled",
		})
	}, adminMiddleware)

	// Pause a model install (admin only). Unlike cancel, pause keeps the
	// partial download and the request: the install moves to the paused list
	// and resume goes on with it. GalleryService.PauseOperation says which
	// operations are refused.
	app.POST("/api/operations/:jobID/pause", func(c echo.Context) error {
		jobID := c.Param("jobID")
		xlog.Debug("API request to pause operation", "jobID", jobID)

		if err := galleryService.PauseOperation(jobID); err != nil {
			xlog.Error("Failed to pause operation", "error", err, "jobID", jobID)
			return c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
		}

		opcache.DeleteUUID(jobID)
		return c.JSON(200, map[string]any{
			"success": true,
			"message": "Operation paused",
		})
	}, adminMiddleware)

	app.POST("/api/operations/:jobID/resume", localai.ResumeOperationEndpoint(galleryService, opcache), adminMiddleware)

	// Dismiss a failed operation (acknowledge the error and remove it from the list)
	app.POST("/api/operations/:jobID/dismiss", func(c echo.Context) error {
		jobID := c.Param("jobID")
		xlog.Debug("API request to dismiss operation", "jobID", jobID)

		// Remove the operation from the opcache so it no longer appears
		opcache.DeleteUUID(jobID)

		return c.JSON(200, map[string]any{
			"success": true,
			"message": "Operation dismissed",
		})
	}, adminMiddleware)

	// Retry a failed model install as it was asked. The request is stored with
	// the operation, so a URL or URI import replays from the config it
	// resolved (and the URLs in it), and a gallery install from the element,
	// variant and overrides it had. 404 means nothing is stored (an operation
	// from before requests were kept, or not a model install); the client then
	// falls back to installing by name.
	app.POST("/api/operations/:jobID/retry", func(c echo.Context) error {
		jobID := c.Param("jobID")
		req, ok := galleryService.RetryRequest(jobID)
		if !ok {
			return c.JSON(http.StatusNotFound, map[string]any{
				"error": "no stored install request for this operation",
			})
		}
		xlog.Debug("API request to retry operation", "jobID", jobID, "element", req.GalleryElementName)

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		uid := id.String()

		// Retire the failed entry first, so it reaches the record before the
		// retry takes over its opcache key.
		opcache.DeleteUUID(jobID)
		opcache.Set(req.GalleryElementName, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		req.ID = uid
		req.Origin = changeorigin.Of(c)
		req.Context, req.CancelFunc, req.PauseFunc = ctx, cancelFunc, pauseFunc
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueModelOp(req)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "Installation started",
		})
	}, adminMiddleware)

	// Finished operations. Separate from /api/operations on purpose: that
	// endpoint is polled once a second by every open tab, so the record does
	// not ride along with it.
	app.GET("/api/operations/history", func(c echo.Context) error {
		res := map[string]any{"operations": opcache.History()}
		if keep := galleryService.ChangeRetention(); keep != nil {
			res["retention"] = keep
		}
		return c.JSON(200, res)
	}, adminMiddleware)

	// Clear the record. Live operations and undismissed failures are untouched.
	app.DELETE("/api/operations/history", func(c echo.Context) error {
		if err := opcache.ClearHistory(); err != nil {
			xlog.Error("could not clear the operation record", "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}
		return c.JSON(200, map[string]any{
			"success": true,
		})
	}, adminMiddleware)

	// Model Gallery APIs (admin only)
	app.GET("/api/models", func(c echo.Context) error {
		// Trimmed once, here, so "is the user searching?" has a single answer
		// for both the search itself and the variant collapse below.
		// Whitespace is not a lookup: an untrimmed blank term used to narrow
		// the listing to whatever happened to contain a space.
		term := strings.TrimSpace(c.QueryParam("term"))
		tag := c.QueryParam("tag")
		page := c.QueryParam("page")
		if page == "" {
			page = "1"
		}
		items := c.QueryParam("items")
		if items == "" {
			items = "9"
		}

		models, sourceFailures, err := gallery.AvailableGalleryModelsCached(appConfig.Galleries, appConfig.SystemState)
		if err != nil {
			xlog.Error("could not list models from galleries", "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}
		// The filters below rebind models, so keep the unfiltered gallery for
		// the questions that are about the gallery as a whole rather than about
		// the current result set, such as which entries another entry already
		// offers as a variant.
		allModels := models

		// Get all available tags
		allTags := map[string]struct{}{}
		tags := []string{}
		for _, m := range models {
			for _, t := range m.Tags {
				allTags[t] = struct{}{}
			}
		}
		for t := range allTags {
			tags = append(tags, t)
		}
		slices.Sort(tags)

		// Get all available backends (before filtering so dropdown always shows all)
		allBackendsMap := map[string]struct{}{}
		for _, m := range models {
			if b := m.Backend; b != "" {
				allBackendsMap[b] = struct{}{}
			}
		}
		backendNames := make([]string, 0, len(allBackendsMap))
		for b := range allBackendsMap {
			backendNames = append(backendNames, b)
		}
		slices.Sort(backendNames)

		// Filter by usecase tags (comma-separated for multi-select).
		if tag != "" {
			var combinedFlag config.ModelConfigUsecase
			hasMultimodal := false
			var plainTags []string
			for _, t := range strings.Split(tag, ",") {
				t = strings.TrimSpace(t)
				if t == multimodalFilterKey {
					hasMultimodal = true
				} else if flag, ok := usecaseFilters[t]; ok {
					combinedFlag |= flag
				} else if t != "" {
					plainTags = append(plainTags, t)
				}
			}
			if hasMultimodal {
				models = gallery.FilterGalleryModelsByMultimodal(models)
			}
			if combinedFlag != config.FLAG_ANY {
				models = gallery.FilterGalleryModelsByUsecase(models, combinedFlag)
			}
			for _, pt := range plainTags {
				models = gallery.GalleryElements[*gallery.GalleryModel](models).FilterByTag(pt)
			}
		}
		if term != "" {
			models = gallery.GalleryElements[*gallery.GalleryModel](models).Search(term)
		}

		// Filter by backend if requested
		backendFilter := c.QueryParam("backend")
		if backendFilter != "" {
			var filtered gallery.GalleryElements[*gallery.GalleryModel]
			for _, m := range models {
				if m.Backend == model.ResolveBrandName(backendFilter) {
					filtered = append(filtered, m)
				}
			}
			models = filtered
		}

		// Collapse the listing to one row per model: report every match at the
		// entry installable in its own right, so an individual build a parent
		// already offers as a variant is reported as that parent rather than as
		// a row of its own. What survives is the deduplicated gallery, rather
		// than one row per quantization.
		//
		// Off by default so the response with the parameter absent is exactly
		// what it was.
		//
		// The parent map is computed over the whole gallery rather than over
		// what the other filters left, so an entry is grouped because a parent
		// offers it, never because of what the user searched or picked.
		//
		// A hidden build is substituted by the entry that offers it rather than
		// simply dropped. Dropping was sufficient while nothing could narrow the
		// listing: every parent was present, so a hidden build always had its
		// parent on screen anyway. Once a term can remove the parent, dropping
		// answers "no models found" for a build the gallery does hold, which
		// reads as "that model does not exist". Substituting keeps the promise
		// of the grouped view instead: searching sees every build, and a match
		// is reported at the row the user can act on.
		//
		// Deliberately after search, tag and backend, so every filter is judged
		// against the build that really carries the name, tag or backend, never
		// against a parent that merely offers it. Substituting first would let a
		// backend filter match a parent whose own backend is something else. The
		// price is that the surfaced row shows the parent's own metadata while
		// the match was on one of its variants, which is what grouping means.
		//
		// A parent already in the result keeps its own position and absorbs its
		// matching variants there, so the browsing listing is ordered exactly as
		// it was; a parent surfaced only by a variant takes the position of the
		// first variant that surfaced it. Either way it appears exactly once.
		//
		// term is already trimmed, so a stray space in the search box does not
		// count as a search and cannot silently widen the match set.
		//
		// Server-side because the listing paginates at 9 items; filtering the
		// current page in the client would leave the page count describing the
		// unfiltered set and hand the user empty pages. Substituting here, above
		// the totals, is what keeps the count and the page math describing the
		// set the user is actually handed.
		if c.QueryParam("collapse_variants") == "true" {
			parents := gallery.VariantParents(allModels)
			present := make(map[string]struct{}, len(models))
			for _, m := range models {
				present[m.ID()] = struct{}{}
			}
			collapsed := make(gallery.GalleryElements[*gallery.GalleryModel], 0, len(models))
			surfaced := make(map[string]struct{}, len(models))
			for _, m := range models {
				row := m
				if parent, hidden := parents[m.ID()]; hidden {
					// The parent is in the result on its own merits and will be
					// emitted at its own position, so dropping the variant here
					// is what keeps that position.
					if _, parentMatched := present[parent.ID()]; parentMatched {
						continue
					}
					// One hop only. VariantParents never reports an entry that
					// declares variants, so a parent is never itself hidden and
					// a second hop cannot be needed; refusing to take one anyway
					// is what makes a malformed gallery terminate rather than
					// loop.
					row = parent
				}
				if _, dup := surfaced[row.ID()]; dup {
					continue
				}
				surfaced[row.ID()] = struct{}{}
				collapsed = append(collapsed, row)
			}
			models = collapsed
		}

		// Capability filters are derived from the effective gallery model
		// configuration. In particular, voice cloning is variant-sensitive, so
		// filtering by the TTS usecase or backend name alone would advertise
		// incompatible CustomVoice/VoiceDesign models.
		capabilityFilter := strings.ToLower(strings.TrimSpace(c.QueryParam("capability")))
		switch capabilityFilter {
		case "":
		case voiceCloningCapability:
			filtered := make(gallery.GalleryElements[*gallery.GalleryModel], 0, len(models))
			for _, m := range models {
				if m.VoiceCloningCapability(appConfig.SystemState.Model.ModelsPath) != nil {
					filtered = append(filtered, m)
				}
			}
			models = filtered
		default:
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("unsupported capability filter %q", capabilityFilter),
			})
		}

		// Get model statuses
		processingModelsData, taskTypes := opcache.GetStatus()

		// Apply sorting if requested
		sortBy := c.QueryParam("sort")
		sortOrder := c.QueryParam("order")
		if sortOrder == "" {
			sortOrder = ascSortOrder
		}

		switch sortBy {
		case nameSortFieldName:
			models = gallery.GalleryElements[*gallery.GalleryModel](models).SortByName(sortOrder)
		case repositorySortFieldName:
			models = gallery.GalleryElements[*gallery.GalleryModel](models).SortByRepository(sortOrder)
		case licenseSortFieldName:
			models = gallery.GalleryElements[*gallery.GalleryModel](models).SortByLicense(sortOrder)
		case statusSortFieldName:
			models = gallery.GalleryElements[*gallery.GalleryModel](models).SortByInstalled(sortOrder)
		}

		pageNum, err := strconv.Atoi(page)
		if err != nil || pageNum < 1 {
			pageNum = 1
		}

		itemsNum, err := strconv.Atoi(items)
		if err != nil || itemsNum < 1 {
			itemsNum = 9
		}

		totalPages := int(math.Ceil(float64(len(models)) / float64(itemsNum)))
		totalModels := len(models)

		if pageNum > 0 {
			models = models.Paginate(pageNum, itemsNum)
		}

		// Convert models to JSON-friendly format and deduplicate by ID
		modelsJSON := make([]map[string]any, 0, len(models))
		seenIDs := make(map[string]bool)

		for _, m := range models {
			modelID := m.ID()

			// Skip duplicate IDs to prevent Alpine.js x-for errors
			if seenIDs[modelID] {
				xlog.Debug("Skipping duplicate model ID", "modelID", modelID)
				continue
			}
			seenIDs[modelID] = true

			currentlyProcessing := opcache.Exists(modelID)
			jobID := ""
			isDeletionOp := false
			if currentlyProcessing {
				jobID = opcache.Get(modelID)
				status := galleryService.GetStatus(jobID)
				if status != nil && status.Deletion {
					isDeletionOp = true
				}
			}

			_, trustRemoteCodeExists := m.Overrides["trust_remote_code"]

			obj := map[string]any{
				"id":              modelID,
				"name":            m.Name,
				"description":     m.Description,
				"icon":            m.Icon,
				"license":         m.License,
				"urls":            m.URLs,
				"tags":            m.Tags,
				"gallery":         m.Gallery.Name,
				"installed":       m.Installed,
				"processing":      currentlyProcessing,
				"jobID":           jobID,
				"isDeletion":      isDeletionOp,
				"trustRemoteCode": trustRemoteCodeExists,
				"additionalFiles": m.AdditionalFiles,
				"backend":         m.Backend,
				"voice_cloning":   m.VoiceCloningCapability(appConfig.SystemState.Model.ModelsPath),
			}

			// Only the cheap declaration flag, never the description itself.
			// Describing a variant probes every referenced entry's weight files
			// over the network, so doing it here would cost one page load
			// (entries x variants) serial round trips; a client that wants the
			// description asks /api/models/variants/:id for one entry at a
			// time, exactly as it already does for VRAM estimates.
			//
			// The flag is omitted rather than sent as false so an entry that
			// declares nothing stays byte-for-byte what it was before variants
			// existed, and so a client never asks about it.
			if m.HasVariants() {
				obj["has_variants"] = true
			}

			modelsJSON = append(modelsJSON, obj)
		}

		prevPage := pageNum - 1
		nextPage := pageNum + 1
		if prevPage < 1 {
			prevPage = 1
		}
		if nextPage > totalPages {
			nextPage = totalPages
		}

		// Calculate installed models count (models with configs + models without configs)
		modelConfigs := cl.GetAllModelsConfigs()
		modelsWithoutConfig, _ := galleryop.ListModels(cl, ml, config.NoFilterFn, galleryop.LOOSE_ONLY)
		installedModelsCount := len(modelConfigs) + len(modelsWithoutConfig)

		ramInfo, _ := xsysinfo.GetSystemRAMInfo()

		listing := map[string]any{
			"models":           modelsJSON,
			"repositories":     appConfig.Galleries,
			"allTags":          tags,
			"allBackends":      backendNames,
			"processingModels": processingModelsData,
			"taskTypes":        taskTypes,
			"availableModels":  totalModels,
			"installedModels":  installedModelsCount,
			"ramTotal":         ramInfo.Total,
			"ramUsed":          ramInfo.Used,
			"ramUsagePercent":  ramInfo.UsagePercent,
			"currentPage":      pageNum,
			"totalPages":       totalPages,
			"prevPage":         prevPage,
			"nextPage":         nextPage,
			// Sources that could not be read; the rest of the listing is still served.
			"warnings": warningsOrEmpty(sourceFailures),
		}

		// The ram* fields above stay the controller's own, so nothing that
		// reads them changes meaning; a client sizing models reads this
		// instead, and it is absent entirely in single-node mode.
		if block := clusterResourceBlock(resolveClusterMemory(c.Request().Context(), clusterMemory)); block != nil {
			listing["cluster"] = block
		}

		return c.JSON(200, listing)
	}, adminMiddleware)

	// Returns installed models with their capability flags for UI filtering
	app.GET("/api/models/capabilities", func(c echo.Context) error {
		modelConfigs := cl.GetAllModelsConfigs()
		modelsWithoutConfig, _ := galleryop.ListModels(cl, ml, config.NoFilterFn, galleryop.LOOSE_ONLY)

		type loadedOn struct {
			NodeID     string `json:"node_id"`
			NodeName   string `json:"node_name"`
			State      string `json:"state"`
			NodeStatus string `json:"node_status"`
		}
		type modelCapability struct {
			UpscaleScale     int                      `json:"upscaleScale,omitempty"`
			ThreeDOperations []schema.ThreeDOperation `json:"three_d_operations,omitempty"`
			ID               string                   `json:"id"`
			Capabilities     []string                 `json:"capabilities"`
			Backend          string                   `json:"backend"`
			// ContextSize is the window one request can use, in tokens. The
			// chat page reads it to offer a model whose window is large
			// enough for the chat agent. Absent when the model has no
			// config here (a remote or loose model).
			ContextSize  int                            `json:"context_size,omitempty"`
			Disabled     bool                           `json:"disabled"`
			Pinned       bool                           `json:"pinned"`
			VoiceCloning *config.VoiceCloningCapability `json:"voice_cloning,omitempty"`
			// LoadedOn is populated only when the node registry is active
			// (distributed mode). Lets the UI show "loaded on worker-1" without
			// the operator having to expand every node manually. An empty slice
			// with nil reports "no loaded replicas" vs. nil reports "not in
			// cluster mode" — the frontend treats both as "no distribution info".
			LoadedOn []loadedOn `json:"loaded_on,omitempty"`
			// Loaded is true when the model is resident now, in this process
			// or, in distributed mode, on a healthy node. Clients that pick a
			// model for the user prefer a loaded one: another may take
			// minutes to start.
			Loaded bool `json:"loaded,omitempty"`
			// Source="registry-only" marks models adopted from the cluster that
			// have no local config yet (ghosts that the reconciler discovered).
			Source string `json:"source,omitempty"`
			// MCP reports that the model config declares MCP servers and MCP is
			// enabled on this instance. Non-admin chat users cannot read the
			// model config (config-json is admin-only), so this is how the chat
			// UI learns it may offer server selection to users holding the
			// `mcp` feature. Server names and commands stay behind
			// /v1/mcp/servers/:model, which is gated by that feature.
			MCP bool `json:"mcp,omitempty"`
			// AliasOf names the model an alias entry resolves to. AliasError
			// is set instead of dropping the entry when the alias cannot be
			// resolved (unknown target or a chain), so a picker can show it
			// as broken rather than hiding it.
			AliasOf    string `json:"alias_of,omitempty"`
			AliasError string `json:"alias_error,omitempty"`
			// Remote is true when a remote backend serves the model: a
			// proxy to another LocalAI or to a cloud endpoint. RemoteID
			// is the id of the remote that owns the entry, when
			// there is one, and only for an admin. UpstreamState is "unavailable" when the remote
			// no longer lists the model, "ok" for any other remote entry,
			// and absent for a local model.
			Remote        bool   `json:"remote"`
			RemoteID      string `json:"remote_id,omitempty"`
			UpstreamState string `json:"upstream_state,omitempty"`
		}

		// One lookup per request, and none when no model is remote. Without the service (its store could not
		// be opened) there is no remote state to report.
		unavailable := map[string]bool{}
		anyRemote := slices.ContainsFunc(modelConfigs, func(m config.ModelConfig) bool { return config.IsRemoteBackend(m.Backend) })
		// Any signed-in user reads this route; the id of a remote is for
		// admins, who manage remotes. With authentication off every caller
		// is an admin.
		user := auth.GetUser(c)
		showRemoteID := user == nil || user.Role == auth.RoleAdmin
		if svc := applicationInstance.Remotes(); anyRemote && svc != nil {
			if conns, err := svc.List(c.Request().Context()); err == nil {
				for _, conn := range conns {
					for _, name := range conn.Unavailable {
						unavailable[name] = true
					}
				}
			} else {
				xlog.Warn("Remotes could not be listed for the capabilities payload", "error", err)
			}
		}

		// Join with the node registry when we have one (distributed mode). A
		// single registry fetch + map join beats per-model queries for the
		// 100-model case.
		var loadedByModel map[string][]loadedOn
		if ds := applicationInstance.Distributed(); ds != nil && ds.Registry != nil {
			nodeModels, err := ds.Registry.ListAllLoadedModels(c.Request().Context())
			if err == nil {
				allNodes, _ := ds.Registry.List(c.Request().Context())
				nameByID := make(map[string]string, len(allNodes))
				statusByID := make(map[string]string, len(allNodes))
				for _, n := range allNodes {
					nameByID[n.ID] = n.Name
					statusByID[n.ID] = n.Status
				}
				loadedByModel = make(map[string][]loadedOn)
				for _, nm := range nodeModels {
					loadedByModel[nm.ModelName] = append(loadedByModel[nm.ModelName], loadedOn{
						NodeID:     nm.NodeID,
						NodeName:   nameByID[nm.NodeID],
						State:      nm.State,
						NodeStatus: statusByID[nm.NodeID],
					})
				}
			}
		}

		resident := map[string]bool{}
		for _, m := range ml.ListLoadedModels() {
			resident[m.ID] = true
		}
		result := make([]modelCapability, 0, len(modelConfigs)+len(modelsWithoutConfig))
		seen := make(map[string]bool, len(modelConfigs)+len(modelsWithoutConfig))
		for _, cfg := range modelConfigs {
			seen[cfg.Name] = true
			// An alias keeps its own ID, disabled and pinned state (they are
			// what the owner manages), but everything that describes what the
			// model can do comes from the model that serves it.
			effective := &cfg
			entry := modelCapability{ID: cfg.Name, Disabled: cfg.IsDisabled(), Pinned: cfg.IsPinned()}
			if resolved, isAlias, err := cl.ResolveAlias(&cfg); err != nil {
				xlog.Warn("Model alias cannot be resolved", "alias", cfg.Name, "target", cfg.Alias, "error", err)
				entry.AliasOf, entry.AliasError = cfg.Alias, err.Error()
				entry.Capabilities = []string{}
				result = append(result, entry)
				continue
			} else if isAlias {
				effective, entry.AliasOf = resolved, cfg.Alias
			}
			entry.Capabilities = effective.UsecaseStrings()
			entry.UpscaleScale = config.UpscaleScaleFromOptions(*effective)
			entry.ThreeDOperations = effective.ThreeDOperations()
			entry.Backend = effective.Backend
			if entry.Remote = effective.ServesRemotely(); entry.Remote {
				if showRemoteID {
					entry.RemoteID = effective.Proxy.Remote
				}
				entry.UpstreamState = "ok"
				if unavailable[effective.Name] {
					entry.UpstreamState = "unavailable"
				}
			}
			sized := *effective
			if sized.ContextSize == nil && appConfig.ContextSize > 0 {
				sized.ContextSize = &appConfig.ContextSize
			}
			entry.ContextSize = corebackend.EffectiveRequestContextSize(sized)
			entry.VoiceCloning = config.VoiceCloningForModel(effective)
			entry.LoadedOn = loadedByModel[effective.Name]
			entry.Loaded = effective.ResidentIn(resident) || len(entry.LoadedOn) > 0
			mcp := effective.EffectiveMCP()
			entry.MCP = !appConfig.DisableMCP && mcp.HasMCPServers()
			result = append(result, entry)
		}
		for _, name := range modelsWithoutConfig {
			seen[name] = true
			result = append(result, modelCapability{
				ID:           name,
				Capabilities: []string{},
				LoadedOn:     loadedByModel[name],
				Loaded:       resident[name] || len(loadedByModel[name]) > 0,
			})
		}
		// Emit entries for cluster models that have no local config — these
		// are the actual ghosts. Without this the operator would have no way
		// to see a model the cluster is running if its config file wasn't
		// synced to this frontend's filesystem.
		for name, loc := range loadedByModel {
			if seen[name] {
				continue
			}
			result = append(result, modelCapability{
				ID:           name,
				Capabilities: []string{},
				LoadedOn:     loc,
				Loaded:       true,
				Source:       "registry-only",
			})
		}

		// Filter by user's model allowlist if auth is enabled
		if authDB := applicationInstance.AuthDB(); authDB != nil {
			if user := auth.GetUser(c); user != nil && user.Role != auth.RoleAdmin {
				perm, err := auth.GetCachedUserPermissions(c, authDB, user.ID)
				if err == nil && perm.AllowedModels.Enabled {
					allowed := map[string]bool{}
					for _, m := range perm.AllowedModels.Models {
						allowed[m] = true
					}
					filtered := make([]modelCapability, 0, len(result))
					for _, mc := range result {
						if allowed[mc.ID] {
							filtered = append(filtered, mc)
						}
					}
					result = filtered
				}
			}
		}

		return c.JSON(200, map[string]any{
			"data": result,
		})
	})

	// Returns a mapping of backend names to the usecase filter keys they support.
	// Used by the gallery frontend to grey out usecase filter buttons when a
	// backend is selected.
	app.GET("/api/backends/usecases", func(c echo.Context) error {
		result := make(map[string][]string, len(config.BackendCapabilities))
		for name, cap := range config.BackendCapabilities {
			var keys []string
			for _, uc := range cap.PossibleUsecases {
				if _, ok := usecaseFilters[uc]; ok {
					keys = append(keys, uc)
				}
			}
			slices.Sort(keys)
			result[name] = keys
		}

		return c.JSON(200, result)
	}, adminMiddleware)

	// Returns VRAM/size estimates for a single gallery model at multiple
	// context sizes. The frontend calls this per-model so the gallery page
	// can load instantly and fill in estimates asynchronously.
	// Query params:
	//   contexts - comma-separated context sizes (default: config.DefaultEstimateContextSize)
	app.GET("/api/models/estimate/:id", func(c echo.Context) error {
		modelID, err := url.QueryUnescape(c.Param("id"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid model ID"})
		}

		contextSizes := parseContextSizes(c.QueryParam("contexts"))

		// Look up the model from the gallery to build the estimate input.
		models, _, err := gallery.AvailableGalleryModelsCached(appConfig.Galleries, appConfig.SystemState)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}

		model := gallery.FindGalleryElement(models, modelID)
		if model == nil {
			return c.JSON(http.StatusNotFound, map[string]any{"error": "model not found"})
		}

		input := gallery.EstimateInput(model)
		if len(input.Files) == 0 && input.HFRepo == "" && input.Size == "" {
			return c.JSON(200, vram.MultiContextEstimate{})
		}

		ctx, cancel := context.WithTimeout(c.Request().Context(), 10*time.Second)
		defer cancel()
		result, err := vram.EstimateModelMultiContext(ctx, input, contextSizes)
		if err != nil {
			xlog.Debug("model estimate failed", "model", modelID, "error", err)
			return c.JSON(200, vram.MultiContextEstimate{})
		}

		return c.JSON(200, result)
	}, adminMiddleware)

	// The curated first-run recommendation. Every signed-in user may read it,
	// so a person who cannot install still sees what to ask an administrator
	// for; installing stays behind adminMiddleware below.
	recommended := localai.NewRecommendedModelsService(appConfig, func(ctx context.Context) localai.RecommendedHardware {
		// In distributed mode the models run on the best single node, the same
		// reading every other model-sizing surface uses.
		if reading := resolveClusterMemory(ctx, clusterMemory); reading != nil && reading.TotalMemory > 0 {
			hw := localai.RecommendedHardware{Scope: "cluster", NodeName: reading.NodeName}
			if reading.IsGPU {
				hw.Memory.PerDeviceVRAM = reading.TotalMemory
			} else {
				hw.Memory.SystemRAM = reading.TotalMemory
			}
			return hw
		}
		return localai.LocalRecommendedHardware(ctx)
	})
	app.GET("/api/models/recommended", localai.RecommendedModelsEndpoint(recommended))

	// Returns the selectable builds of a single gallery model and which one
	// auto-selection would install on this host. Companion to estimate/:id and
	// for the same reason: describing variants probes each referenced entry's
	// weight files over the network, so the gallery listing must stay free of
	// it and the frontend fills pickers in per-entry, on demand.
	//
	// An entry that declares no variants is not an error; it answers with an
	// empty description, so a client that asks anyway gets a well-formed reply
	// rather than a 404 it has to special-case.
	app.GET("/api/models/variants/:id", func(c echo.Context) error {
		modelID, err := url.QueryUnescape(c.Param("id"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid model ID"})
		}

		models, _, err := gallery.AvailableGalleryModelsCached(appConfig.Galleries, appConfig.SystemState)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}

		model := gallery.FindGalleryElement(models, modelID)
		if model == nil {
			return c.JSON(http.StatusNotFound, map[string]any{"error": "model not found"})
		}

		// An allocated slice rather than the zero value, so "nothing
		// selectable" serializes as [] and a client can iterate the reply
		// without first distinguishing it from null.
		empty := gallery.EntryVariants{Variants: []gallery.VariantView{}}

		// The full, unpaginated list: a variant references another gallery
		// entry by name and that entry need not be anywhere near this one.
		env := clusterModelEnv(c.Request().Context(), appConfig.SystemState, clusterMemory, clusterCapabilities)
		view, err := gallery.DescribeVariants(models, model, env)
		if err != nil {
			// A malformed variant list must not break the picker; the entry
			// just reports nothing selectable and installs as-is.
			xlog.Debug("could not describe model variants", "model", modelID, "error", err)
			return c.JSON(200, empty)
		}
		if view == nil {
			return c.JSON(200, empty)
		}

		return c.JSON(200, view)
	}, adminMiddleware)

	app.POST("/api/models/install/:id", func(c echo.Context) error {
		galleryID := c.Param("id")
		// URL decode the gallery ID (e.g., "localai%40model" -> "localai@model")
		galleryID, err := url.QueryUnescape(galleryID)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid model ID",
			})
		}
		// Optional: one of the variants the listing reported for this entry.
		// Absent means auto-select, which is what the listing's auto_variant
		// already told the client would happen.
		variant := c.QueryParam("variant")
		// Optional: the context window to install with, as the recommendation
		// reports it. It is written into the installed config as an explicit
		// context_size, so a model whose gallery entry sets a window the host
		// cannot hold still loads. Absent means the entry's own config.
		contextSize, err := parseInstallContextSize(c.QueryParam("context_size"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
		}
		xlog.Debug("API job submitted to install", "galleryID", galleryID, "variant", variant, "context_size", contextSize)

		if refused, err := localai.RefuseUnknownModel(c, appConfig.Galleries, appConfig.SystemState, galleryID); refused {
			return err
		}

		if refused, err := localai.RefuseModelWithoutBackend(c, appConfig, appConfig.Galleries, galleryID, variant, galleryService.BackendManager().BackendAvailable); refused {
			return err
		}

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		uid := id.String()
		opcache.Set(galleryID, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			GalleryElementName: galleryID,
			Variant:            variant,
			Galleries:          appConfig.Galleries,
			BackendGalleries:   appConfig.BackendGalleries,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
		}
		if contextSize > 0 {
			op.Req.Overrides = map[string]any{"context_size": contextSize}
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueModelOp(op)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "Installation started",
		})
	}, adminMiddleware)

	app.POST("/api/models/delete/:id", func(c echo.Context) error {
		galleryID := c.Param("id")
		// URL decode the gallery ID
		galleryID, err := url.QueryUnescape(galleryID)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid model ID",
			})
		}
		xlog.Debug("API job submitted to delete", "galleryID", galleryID)

		var galleryName = galleryID
		if strings.Contains(galleryID, "@") {
			galleryName = strings.Split(galleryID, "@")[1]
		}

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		uid := id.String()

		opcache.Set(galleryID, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			Delete:             true,
			GalleryElementName: galleryName,
			Galleries:          appConfig.Galleries,
			BackendGalleries:   appConfig.BackendGalleries,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueModelOp(op)
		cl.RemoveModelConfig(galleryName)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "Deletion started",
		})
	}, adminMiddleware)

	// Removed: it rewrote a config synchronously, outside the queue. It
	// answers 410 Gone for one release, pointing at the upgrade route.
	app.POST("/api/models/config/:id", localai.RemovedModelConfigEndpoint(), adminMiddleware)

	// Get installed model config as JSON (used by frontend for MCP detection, etc.)
	app.GET("/api/models/config-json/:name", func(c echo.Context) error {
		modelName := c.Param("name")
		if modelName == "" {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "model name is required",
			})
		}

		modelConfig, exists := cl.GetModelConfig(modelName)
		if !exists {
			return c.JSON(http.StatusNotFound, map[string]any{
				"error": "model configuration not found",
			})
		}

		return c.JSON(http.StatusOK, modelConfig)
	}, adminMiddleware)

	// Config metadata API - returns field metadata for all ~170 config fields
	app.GET("/api/models/config-metadata", localai.ConfigMetadataEndpoint(), adminMiddleware)

	// Autocomplete providers for config fields (dynamic values only)
	app.GET("/api/models/config-metadata/autocomplete/:provider", localai.AutocompleteEndpoint(cl, ml, appConfig), adminMiddleware)

	// PATCH config endpoint - partial update using nested JSON merge
	app.PATCH("/api/models/config-json/:name", localai.PatchConfigEndpoint(cl, galleryService, appConfig, applicationInstance.ModelRevisionLifecycle()), adminMiddleware)

	// VRAM estimation endpoint
	app.POST("/api/models/vram-estimate", localai.VRAMEstimateEndpoint(cl, appConfig), adminMiddleware)

	// Engine runtime settings: the engines and the flag tables the model
	// editor renders from, paste-a-command parsing and the command preview.
	// Pure text handling over a static registry, so every frontend answers the
	// same.
	engines := builtin.Registry()
	app.GET("/api/engines", localai.EngineListEndpoint(engines), adminMiddleware)
	app.GET("/api/engines/:engine/settings-schema", localai.EngineSettingsSchemaEndpoint(engines), adminMiddleware)
	app.POST("/api/engines/:engine/parse-command", localai.EngineParseCommandEndpoint(engines), adminMiddleware)
	app.POST("/api/engines/:engine/command-preview", localai.EngineCommandPreviewEndpoint(engines), adminMiddleware)
	app.POST("/api/engines/:engine/placement", localai.EnginePlacementEndpoint(engines), adminMiddleware)

	// On-disk storage report: per-model sizes, shared files, missing refs
	app.GET("/api/models/storage", localai.ModelStorageEndpoint(appConfig), adminMiddleware)

	if applicationInstance != nil {
		app.GET("/api/models/authorization/:name", localai.CloudAuthorizationEndpoint(cl, applicationInstance.CloudAuth()), adminMiddleware)
		app.POST("/api/models/authorization/:name", localai.UpdateCloudAuthorizationEndpoint(cl, applicationInstance.CloudAuth()), adminMiddleware)
	}

	// Get installed model YAML config for the React model editor
	app.GET("/api/models/edit/:name", func(c echo.Context) error {
		modelName := c.Param("name")
		if decoded, err := url.PathUnescape(modelName); err == nil {
			modelName = decoded
		}
		if modelName == "" {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "model name is required",
			})
		}

		modelConfig, exists := cl.GetModelConfig(modelName)
		if !exists {
			return c.JSON(http.StatusNotFound, map[string]any{
				"error": "model configuration not found",
			})
		}

		modelConfigFile := modelConfig.GetModelConfigFile()
		if modelConfigFile == "" {
			return c.JSON(http.StatusNotFound, map[string]any{
				"error": "model configuration file not found",
			})
		}

		configData, err := os.ReadFile(modelConfigFile) // #nosec G304 -- modelConfigFile is resolved under the models directory by the loader
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": "failed to read configuration file: " + err.Error(),
			})
		}

		response := map[string]any{
			"config": string(configData),
			"name":   modelName,
		}
		// What the editor saves to restore the config of the install, or why
		// it cannot.
		original, missing := modeladmin.OriginalConfig(appConfig.SystemState.Model.ModelsPath, modelName, configData)
		if missing != "" {
			response["original_config_missing"] = missing
		} else {
			response["original_config"] = string(original)
		}
		return c.JSON(http.StatusOK, response)
	}, adminMiddleware)

	app.GET("/api/models/job/:uid", func(c echo.Context) error {
		jobUID := c.Param("uid")

		status := galleryService.GetStatus(jobUID)
		if status == nil {
			// Job is queued but hasn't started processing yet
			return c.JSON(200, map[string]any{
				"progress":           0,
				"message":            "Operation queued",
				"galleryElementName": "",
				"processed":          false,
				"deletion":           false,
				"queued":             true,
			})
		}

		response := map[string]any{
			"progress":           status.Progress,
			"message":            status.Message,
			"galleryElementName": status.GalleryElementName,
			"processed":          status.Processed,
			"deletion":           status.Deletion,
			"queued":             false,
		}

		if status.Error != nil {
			response["error"] = status.Error.Error()
		}
		if status.StorageLimit != nil {
			response["storage_limit"] = status.StorageLimit
		}

		if status.Progress == 100 && status.Processed && status.Message == "completed" {
			opcache.DeleteUUID(jobUID)
			response["completed"] = true
		}

		return c.JSON(200, response)
	}, adminMiddleware)

	// Backend Gallery APIs
	app.GET("/api/backends", func(c echo.Context) error {
		term := c.QueryParam("term")
		tag := c.QueryParam("tag")
		page := c.QueryParam("page")
		if page == "" {
			page = "1"
		}
		items := c.QueryParam("items")
		if items == "" {
			items = "9"
		}

		backends, sourceFailures, err := gallery.AvailableBackendsUnfiltered(appConfig.BackendGalleries, appConfig.SystemState)
		if err != nil {
			xlog.Error("could not list backends from galleries", "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		// Collect concrete backend names that are referenced by any meta backend's
		// CapabilitiesMap. These are the per-capability variants the UI hides by
		// default behind "Show all" (the meta backend is the preferred entry).
		aliasedByMeta := make(map[string]bool)
		for _, b := range backends {
			if !b.IsMeta() {
				continue
			}
			for _, concreteName := range b.CapabilitiesMap {
				aliasedByMeta[concreteName] = true
			}
		}

		// Use the BackendManager's list to determine installed status.
		// In standalone mode this checks the local filesystem; in distributed
		// mode it aggregates from all healthy worker nodes.
		installedBackends, listErr := galleryService.ListBackends()
		if listErr == nil {
			for i, b := range backends {
				if installedBackends.Exists(b.GetName()) {
					backends[i].Installed = true
				}
			}
		}

		// Get all available tags
		allTags := map[string]struct{}{}
		tags := []string{}
		for _, b := range backends {
			for _, t := range b.Tags {
				allTags[t] = struct{}{}
			}
		}
		for t := range allTags {
			tags = append(tags, t)
		}
		slices.Sort(tags)

		if tag != "" {
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).FilterByTag(tag)
		}
		if term != "" {
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).Search(term)
		}

		// Get backend statuses
		processingBackendsData, taskTypes := opcache.GetStatus()

		// Apply sorting if requested
		sortBy := c.QueryParam("sort")
		sortOrder := c.QueryParam("order")
		if sortOrder == "" {
			sortOrder = ascSortOrder
		}

		switch sortBy {
		case nameSortFieldName:
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).SortByName(sortOrder)
		case repositorySortFieldName:
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).SortByRepository(sortOrder)
		case licenseSortFieldName:
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).SortByLicense(sortOrder)
		case statusSortFieldName:
			backends = gallery.GalleryElements[*gallery.GalleryBackend](backends).SortByInstalled(sortOrder)
		}

		pageNum, err := strconv.Atoi(page)
		if err != nil || pageNum < 1 {
			pageNum = 1
		}

		itemsNum, err := strconv.Atoi(items)
		if err != nil || itemsNum < 1 {
			itemsNum = 9
		}

		totalPages := int(math.Ceil(float64(len(backends)) / float64(itemsNum)))
		totalBackends := len(backends)

		if pageNum > 0 {
			backends = backends.Paginate(pageNum, itemsNum)
		}

		// Get dev suffix from SystemState for development backend detection
		devSuffix := ""
		if appConfig.SystemState != nil {
			devSuffix = appConfig.SystemState.BackendDevSuffix
		}

		// Convert backends to JSON-friendly format and deduplicate by ID
		backendsJSON := make([]map[string]any, 0, len(backends))
		seenBackendIDs := make(map[string]bool)

		for _, b := range backends {
			backendID := b.ID()

			// Skip duplicate IDs to prevent Alpine.js x-for errors
			if seenBackendIDs[backendID] {
				xlog.Debug("Skipping duplicate backend ID", "backendID", backendID)
				continue
			}
			seenBackendIDs[backendID] = true

			currentlyProcessing := opcache.Exists(backendID)
			jobID := ""
			isDeletionOp := false
			if currentlyProcessing {
				jobID = opcache.Get(backendID)
				status := galleryService.GetStatus(jobID)
				if status != nil && status.Deletion {
					isDeletionOp = true
				}
			}

			// Per-node distribution + parent meta lookup for the install picker.
			// `nodes` populates the Nodes column on the gallery; `metaBackendFor`
			// lets the picker name the parent (e.g. "CPU build of llama-cpp")
			// without re-walking the whole gallery on the client.
			var perNode []gallery.NodeBackendRef
			if installedBackends != nil {
				if sb, ok := installedBackends.Get(b.Name); ok {
					perNode = sb.Nodes
				}
			}

			backendsJSON = append(backendsJSON, map[string]any{
				"id":             backendID,
				"name":           b.Name,
				"description":    b.Description,
				"icon":           b.Icon,
				"license":        b.License,
				"urls":           b.URLs,
				"tags":           b.Tags,
				"gallery":        b.Gallery.Name,
				"installed":      b.Installed,
				"version":        b.Version,
				"processing":     currentlyProcessing,
				"jobID":          jobID,
				"isDeletion":     isDeletionOp,
				"isMeta":         b.IsMeta(),
				"isAlias":        aliasedByMeta[b.Name],
				"isDevelopment":  b.IsDevelopment(devSuffix),
				"capabilities":   b.CapabilitiesMap,
				"metaBackendFor": metaParentOf(b.Name, backends),
				"nodes":          perNode,
			})
		}

		prevPage := pageNum - 1
		nextPage := pageNum + 1
		if prevPage < 1 {
			prevPage = 1
		}
		if nextPage > totalPages {
			nextPage = totalPages
		}

		// Calculate installed backends count (reuse the already-fetched data)
		installedBackendsCount := 0
		if listErr == nil {
			installedBackendsCount = len(installedBackends)
		} else {
			// Fallback to local listing if manager listing failed
			if localBackends, localErr := gallery.ListSystemBackends(appConfig.SystemState); localErr == nil {
				installedBackendsCount = len(localBackends)
			}
		}

		// Get the detected system capability
		detectedCapability := ""
		if appConfig.SystemState != nil {
			detectedCapability = appConfig.SystemState.DetectedCapability()
		}

		return c.JSON(200, map[string]any{
			"backends":                  backendsJSON,
			"repositories":              appConfig.BackendGalleries,
			"allTags":                   tags,
			"processingBackends":        processingBackendsData,
			"taskTypes":                 taskTypes,
			"availableBackends":         totalBackends,
			"installedBackends":         installedBackendsCount,
			"currentPage":               pageNum,
			"totalPages":                totalPages,
			"prevPage":                  prevPage,
			"nextPage":                  nextPage,
			"systemCapability":          detectedCapability,
			"preferDevelopmentBackends": appConfig.PreferDevelopmentBackends,
			"warnings":                  warningsOrEmpty(sourceFailures),
		})
	}, adminMiddleware)

	app.POST("/api/backends/install/:id", func(c echo.Context) error {
		backendID := c.Param("id")
		// URL decode the backend ID
		backendID, err := url.QueryUnescape(backendID)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid backend ID",
			})
		}
		backendID = model.ResolveBrandName(backendID)
		xlog.Debug("API job submitted to install backend", "backendID", backendID)

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		uid := id.String()
		opcache.SetBackend(backendID, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			GalleryElementName: backendID,
			Galleries:          appConfig.BackendGalleries,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
			// The React UI's "Reinstall backend" action reuses this route, so
			// the op must force even when the backend is already installed.
			Force: true,
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueBackendOp(op)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "Backend installation started",
		})
	}, adminMiddleware, middleware.RequireBackendInstallEnabled(appConfig))

	// Install backend from external source (OCI image, URL, or path)
	app.POST("/api/backends/install-external", func(c echo.Context) error {
		// Request body structure
		type ExternalBackendRequest struct {
			URI   string `json:"uri"`
			Name  string `json:"name"`
			Alias string `json:"alias"`
		}

		var req ExternalBackendRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid request body",
			})
		}

		// Validate required fields
		if req.URI == "" {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "uri is required",
			})
		}

		xlog.Debug("API job submitted to install external backend", "uri", req.URI, "name", req.Name, "alias", req.Alias)

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		uid := id.String()

		// Use URI as the key for opcache, or name if provided
		cacheKey := req.URI
		if req.Name != "" {
			cacheKey = req.Name
		}
		opcache.SetBackend(cacheKey, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			GalleryElementName: req.Name, // May be empty, will be derived during installation
			Galleries:          appConfig.BackendGalleries,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
			ExternalURI:        req.URI,
			ExternalName:       req.Name,
			ExternalAlias:      req.Alias,
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueBackendOp(op)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "External backend installation started",
		})
	}, adminMiddleware, middleware.RequireBackendInstallEnabled(appConfig))

	app.POST("/api/backends/delete/:id", func(c echo.Context) error {
		backendID := c.Param("id")
		// URL decode the backend ID
		backendID, err := url.QueryUnescape(backendID)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid backend ID",
			})
		}
		backendID = model.ResolveBrandName(backendID)
		xlog.Debug("API job submitted to delete backend", "backendID", backendID)

		var backendName = backendID
		if strings.Contains(backendID, "@") {
			backendName = strings.Split(backendID, "@")[1]
		}

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		uid := id.String()

		opcache.SetBackend(backendID, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			Delete:             true,
			GalleryElementName: backendName,
			Galleries:          appConfig.BackendGalleries,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueBackendOp(op)

		return c.JSON(200, map[string]any{
			"jobID":   uid,
			"message": "Backend deletion started",
		})
	}, adminMiddleware)

	app.GET("/api/backends/job/:uid", func(c echo.Context) error {
		jobUID := c.Param("uid")

		status := galleryService.GetStatus(jobUID)
		if status == nil {
			// Job is queued but hasn't started processing yet
			return c.JSON(200, map[string]any{
				"progress":           0,
				"message":            "Operation queued",
				"galleryElementName": "",
				"processed":          false,
				"deletion":           false,
				"queued":             true,
			})
		}

		response := map[string]any{
			"progress":           status.Progress,
			"message":            status.Message,
			"galleryElementName": status.GalleryElementName,
			"processed":          status.Processed,
			"deletion":           status.Deletion,
			"queued":             false,
		}

		if status.Error != nil {
			response["error"] = status.Error.Error()
		}

		if status.Progress == 100 && status.Processed && status.Message == "completed" {
			opcache.DeleteUUID(jobUID)
			response["completed"] = true
		}

		return c.JSON(200, response)
	}, adminMiddleware)

	// System Backend Deletion API (for installed backends on index page)
	app.POST("/api/backends/system/delete/:name", func(c echo.Context) error {
		backendName := c.Param("name")
		// URL decode the backend name
		backendName, err := url.QueryUnescape(backendName)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid backend name",
			})
		}
		xlog.Debug("API request to delete system backend", "backendName", backendName)

		// Use the gallery service's backend manager, which in distributed mode
		// fans out deletion to worker nodes via NATS.
		if err := galleryService.RecordChange(galleryop.Change{
			Kind: galleryop.ChangeBackend, Action: galleryop.ActionRemove, Element: backendName, Origin: changeorigin.Of(c),
		}, func() error { return galleryService.DeleteBackend(backendName) }); err != nil {
			xlog.Error("Failed to delete backend", "error", err, "backendName", backendName)
			return c.JSON(http.StatusInternalServerError, map[string]any{
				"error": err.Error(),
			})
		}

		return c.JSON(200, map[string]any{
			"success": true,
			"message": "Backend deleted successfully",
		})
	}, adminMiddleware)

	// Backend upgrade APIs
	app.GET("/api/backends/upgrades", func(c echo.Context) error {
		if applicationInstance == nil || applicationInstance.UpgradeChecker() == nil {
			return c.JSON(200, map[string]any{})
		}
		return c.JSON(200, applicationInstance.UpgradeChecker().GetAvailableUpgrades())
	}, adminMiddleware)

	app.POST("/api/backends/upgrades/check", func(c echo.Context) error {
		if applicationInstance == nil || applicationInstance.UpgradeChecker() == nil {
			return c.JSON(200, map[string]any{})
		}
		applicationInstance.UpgradeChecker().TriggerCheck()
		return c.JSON(200, applicationInstance.UpgradeChecker().GetAvailableUpgrades())
	}, adminMiddleware)

	// The read model and the check that waits. A nil checker is safe: the
	// handlers answer with disabled sources.
	var updates localai.BackendUpdatesProvider
	if applicationInstance != nil {
		updates = applicationInstance.UpgradeChecker()
	}
	app.GET("/api/backends/updates", localai.BackendUpdatesEndpoint(updates), adminMiddleware)
	app.POST("/api/backends/updates/check", localai.CheckBackendUpdatesEndpoint(updates), adminMiddleware)

	// Refuses an upgrade that cannot run before it is queued. A nil checker
	// (no application) leaves only the installed check.
	var upgradeChecker localai.UpgradeInfoProvider
	if applicationInstance != nil {
		upgradeChecker = applicationInstance.UpgradeChecker()
	}
	upgradeGuard := localai.NewBackendUpgradeGuard(galleryService, upgradeChecker)

	app.POST("/api/backends/upgrade/:name", localai.BackendUpgradeViaRun(UpgradeRunDepsFor(applicationInstance), upgradeGuard, func(c echo.Context) error {
		backendName := c.Param("name")
		backendName, err := url.QueryUnescape(backendName)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{
				"error": "invalid backend name",
			})
		}

		backendName = model.ResolveBrandName(backendName)

		expectedTo, err := localai.ExpectedToOf(c)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
		}
		if refusal := upgradeGuard.Check(c.Request().Context(), backendName, "", expectedTo); refusal != nil {
			return refusal.Write(c)
		}

		id, err := uuid.NewUUID()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}

		uid := id.String()

		// Register in opcache so the operation shows up in /api/operations
		// and the Backends UI can reflect progress on the affected row.
		opcache.SetBackend(backendName, uid)

		ctx, cancelFunc, pauseFunc := galleryop.NewUserCancellableContext(context.Background())
		op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
			Origin:             changeorigin.Of(c),
			ID:                 uid,
			GalleryElementName: backendName,
			Galleries:          appConfig.BackendGalleries,
			Upgrade:            true,
			Context:            ctx,
			CancelFunc:         cancelFunc,
			PauseFunc:          pauseFunc,
		}
		// Store cancellation function immediately so queued operations can be cancelled
		galleryService.StoreCancellationActions(uid, cancelFunc, pauseFunc)
		galleryService.EnqueueBackendOp(op)

		return c.JSON(200, map[string]any{
			"jobID":     uid,
			"uuid":      uid,
			"statusUrl": fmt.Sprintf("/api/backends/job/%s", uid),
			"message":   "Backend upgrade started",
		})
	}, localai.UIBackendUpgradeAnswer), adminMiddleware, middleware.RequireBackendInstallEnabled(appConfig))

	// Resources API endpoint - unified memory info (GPU if available, otherwise RAM)
	app.GET("/api/resources", func(c echo.Context) error {
		resourceInfo := xsysinfo.GetResourceInfo()

		// Format watchdog interval
		watchdogInterval := "2s" // default
		if appConfig.WatchDogInterval > 0 {
			watchdogInterval = appConfig.WatchDogInterval.String()
		}

		storageSize, _ := getDirectorySize(appConfig.SystemState.Model.ModelsPath)

		response := map[string]any{
			"type":                resourceInfo.Type, // "gpu" or "ram"
			"available":           resourceInfo.Available,
			"gpus":                resourceInfo.GPUs,
			"ram":                 resourceInfo.RAM,
			"aggregate":           resourceInfo.Aggregate,
			"storage_size":        storageSize,
			"reclaimer_enabled":   appConfig.MemoryReclaimerEnabled,
			"reclaimer_threshold": appConfig.MemoryReclaimerThreshold,
			"watchdog_interval":   watchdogInterval,
		}
		// How the GPU reaches its memory (unified, discrete or none), for the
		// memory-aware quick setup of the model editor. It describes this
		// host; in distributed mode the models run on the workers.
		response["memory"] = xsysinfo.HostMemoryOf(resourceInfo.GPUs)

		// The same host readings a distributed worker reports in its
		// heartbeat, so a single-node install can draw the CPU and models-disk
		// gauges the Nodes page draws for a cluster. Each is omitted on a
		// failed read rather than zeroed: 0 cores or 0 free bytes would be a
		// claim, not an absence.
		if cpuInfo, err := xsysinfo.GetCPUInfo(); err == nil {
			response["cpu"] = map[string]any{
				"logical_cores": cpuInfo.LogicalCores,
				"usage_percent": cpuInfo.UsagePercent,
				"load_1":        cpuInfo.Load1,
			}
		}
		if diskInfo, err := xsysinfo.GetDiskInfo(appConfig.SystemState.Model.ModelsPath); err == nil {
			response["disk"] = diskInfo
		}

		response["telemetry"] = hosttelemetry.Local().LiveTelemetry(hosttelemetry.LocalID)

		// An additional field, never a rewrite of the local aggregate above:
		// the resource monitor reports this controller's genuine own usage, and
		// only the model-sizing surfaces read the cluster block.
		if block := clusterResourceBlock(resolveClusterMemory(c.Request().Context(), clusterMemory)); block != nil {
			response["cluster"] = block
		}

		return c.JSON(200, response)
	}, adminMiddleware)

	// The history behind the telemetry of /api/resources: the same shape as
	// GET /api/nodes/:id/history, for the machine that runs this server.
	app.GET("/api/resources/history", localai.ResourcesHistoryEndpoint(applicationInstance.WorkerHistory), adminMiddleware)
	app.GET("/api/resources/history/daily", localai.ResourcesDailyHistoryEndpoint(applicationInstance.WorkerHistory), adminMiddleware)

	if !appConfig.DisableRuntimeSettings {
		// Settings API
		app.GET("/api/settings", localai.GetSettingsEndpoint(applicationInstance), adminMiddleware)
		app.POST("/api/settings", localai.UpdateSettingsEndpoint(applicationInstance), adminMiddleware)
	}

	// Disk prompt cache: the admin reads and clears it; any user clears
	// their own cached prompts.
	app.GET("/api/prompt-cache", localai.PromptCacheStatusEndpoint(applicationInstance), adminMiddleware)
	app.POST("/api/prompt-cache/clear", localai.PromptCacheClearEndpoint(applicationInstance), adminMiddleware)
	app.POST("/api/prompt-cache/reclaim", localai.PromptCacheReclaimEndpoint(applicationInstance), adminMiddleware)
	app.DELETE("/api/prompt-cache/mine", localai.PromptCacheClearMineEndpoint(applicationInstance))

	// Branding / whitelabeling. The read endpoint and the asset server are
	// public so the login screen can render the configured logo and instance
	// name before authentication. Mutations are admin-only. Keep these method-
	// aware exemptions in sync with core/http/auth/public_routes.go.
	app.GET("/api/branding", localai.GetBrandingEndpoint(appConfig))
	app.GET("/branding/asset/:kind", localai.ServeBrandingAssetEndpoint(appConfig))
	app.POST("/api/branding/asset/:kind", localai.UploadBrandingAssetEndpoint(appConfig), adminMiddleware)
	app.DELETE("/api/branding/asset/:kind", localai.DeleteBrandingAssetEndpoint(appConfig), adminMiddleware)

}

// parseInstallContextSize reads the optional context_size of an install
// request. Empty means none (0). A value outside what a model can use is
// refused rather than written into a config that then fails to load.
func parseInstallContextSize(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minInstallContextSize || n > maxInstallContextSize {
		return 0, fmt.Errorf("context_size must be a number of tokens from %d to %d", minInstallContextSize, maxInstallContextSize)
	}
	return n, nil
}

const (
	minInstallContextSize = 512
	maxInstallContextSize = 4 << 20
)
