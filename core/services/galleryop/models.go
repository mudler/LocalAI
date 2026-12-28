package galleryop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/modelscan"
	"github.com/mudler/LocalAI/pkg/safefile"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/xlog"
	"gopkg.in/yaml.v3"
)

const (
	processingMessage = "processing file: %s. Total: %s. Current: %s"
)

func (g *GalleryService) modelHandler(op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig], cl *config.ModelConfigLoader, systemState *system.SystemState) error {
	if op.Upgrade && !op.Delete {
		return g.modelUpgradeHandler(op)
	}
	if op.Delete && cl != nil {
		return cl.WithModelConfigMutation(func() error {
			return g.modelHandlerLocked(op, cl, systemState)
		})
	}
	return g.modelHandlerLocked(op, cl, systemState)
}

func (g *GalleryService) modelHandlerLocked(op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig], cl *config.ModelConfigLoader, systemState *system.SystemState) (returnErr error) {
	utils.ResetDownloadTimers()
	var deleteSnapshot *modelConfigFilesSnapshot
	deleteStarted := false
	deleteCommitted := false
	var priorConfigs []config.ModelConfig
	if op.Delete && cl != nil && systemState != nil {
		var err error
		deleteSnapshot, err = snapshotModelConfigFiles(systemState.Model.ModelsPath)
		if err != nil {
			return err
		}
		priorConfigs = cl.GetAllModelsConfigs()
		defer func() {
			if !deleteStarted || deleteCommitted {
				return
			}
			if err := deleteSnapshot.restore(); err != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("restore model configuration after failed deletion: %w", err))
			}
			cl.ReplaceModelConfigs(priorConfigs)
		}()
	}

	// Dedup check in distributed mode — skip if another instance is already processing this element
	if g.galleryStore != nil && op.GalleryElementName != "" && !op.Delete {
		dup, err := g.galleryStore.FindDuplicate(op.GalleryElementName)
		if err == nil && dup != nil && dup.ID != op.ID {
			g.UpdateStatus(op.ID, &OpStatus{
				Processed: true,
				Message:   fmt.Sprintf(messageOtherInstance+" (op %s)", dup.ID),
			})
			return nil
		}
	}

	// Check if already cancelled
	if op.Context != nil {
		select {
		case <-op.Context.Done():
			g.UpdateStatus(op.ID, &OpStatus{
				Cancelled:          true,
				Processed:          true,
				Message:            "cancelled",
				GalleryElementName: op.GalleryElementName,
			})
			return op.Context.Err()
		default:
		}
	}

	// Starting the operation NARROWS what can be cancelled, which is the reverse
	// of the usual shape: markQueued reports every queued op as cancellable
	// because abandoning it before the worker takes it leaves no trace. From
	// here on that only holds for an install, whose download watches
	// operationCtx. DeleteModel takes no context and cannot be interrupted, so a
	// Cancel button on a running removal is one the server cannot honour.
	g.UpdateStatus(op.ID, &OpStatus{Message: fmt.Sprintf("processing model: %s", op.GalleryElementName), Progress: 0, Cancellable: !op.Delete})

	bridge := newArtifactProgressBridge(func(status *OpStatus) {
		status.GalleryElementName = op.GalleryElementName
		g.UpdateStatus(op.ID, status)
	})
	coalescer := newArtifactProgressCoalescer(250*time.Millisecond, bridge.Sink)
	defer coalescer.Close()
	operationCtx := op.Context
	if operationCtx == nil {
		operationCtx = context.Background()
	}
	operationCtx = modelartifacts.WithProgressSink(operationCtx, coalescer.Sink)
	// A GGUF scan finding is warn-only for the install; it also lands on the
	// operation so the web UI shows it next to the outcome.
	operationCtx = modelscan.WithWarningSink(operationCtx, func(line string) { g.AddWarning(op.ID, line) })
	var knownFiles []gallery.File
	if op.GalleryElement != nil {
		knownFiles = op.GalleryElement.Files
	}
	positions := newFilePositions(knownFiles)
	legacyCoalescer := newLegacyProgressCoalescer(250*time.Millisecond, func(update legacyProgressUpdate) {
		percentage := bridge.ClampLegacy(update.percentage)
		status := &OpStatus{Message: fmt.Sprintf(processingMessage, update.fileName, update.total, update.current), FileName: update.fileName, Progress: percentage, TotalFileSize: update.total, DownloadedFileSize: update.current, Cancellable: true}
		status.FileIndex, status.FileCount = positions.of(update.fileName)
		if currentBytes, ok := parseDisplayedBytes(update.current); ok {
			if totalBytes, totalOK := parseDisplayedBytes(update.total); totalOK {
				status.CurrentBytes = currentBytes
				status.TotalBytes = totalBytes
			}
		}
		status.GalleryElementName = op.GalleryElementName
		g.UpdateStatus(op.ID, status)
	})
	defer legacyCoalescer.Close()

	// displayDownload displays the download progress
	progressCallback := func(fileName string, current string, total string, percentage float64) {
		// Check for cancellation during progress updates
		if op.Context != nil {
			select {
			case <-op.Context.Done():
				return
			default:
			}
		}
		legacyCoalescer.Sink(fileName, current, total, percentage)
		utils.DisplayDownloadFunction(fileName, current, total, percentage)
	}

	var err error
	var incompleteDelete error
	configRevision := ""
	if op.Delete {
		configRevision = fmt.Sprintf("%x", sha256.Sum256([]byte("deleted\x00"+op.GalleryElementName)))
		deleteStarted = true
		err = g.modelManager.DeleteModel(op.GalleryElementName)
		// The configuration is gone, so the model is no longer installed. Files
		// that could not be removed are reported at the end; rolling back here
		// would restore a configuration whose weights are already deleted.
		var incomplete *gallery.IncompleteDeleteError
		if errors.As(err, &incomplete) {
			incompleteDelete = err
			err = nil
		}
	} else {
		if op.BackendAvailability == nil {
			op.BackendAvailability = g.backendManager.BackendAvailable
		}
		if op.ModelLock == nil {
			op.ModelLock = g.getModelLock()
		}
		if op.SpaceReserver == nil {
			op.SpaceReserver = g.getSpaceReserver()
			op.SpaceReserverGate = g.getSpaceReserverGate()
		}
		err = g.modelManager.InstallModel(operationCtx, op, progressCallback)
	}
	if err != nil {
		legacyCoalescer.Close()
		// Check if error is due to cancellation
		if op.Context != nil && errors.Is(err, op.Context.Err()) {
			g.UpdateStatus(op.ID, &OpStatus{
				Cancelled:          true,
				Processed:          true,
				Message:            "cancelled",
				GalleryElementName: op.GalleryElementName,
			})
			return err
		}
		return err
	}

	// Check for cancellation before final steps
	if op.Context != nil {
		select {
		case <-op.Context.Done():
			legacyCoalescer.Close()
			g.UpdateStatus(op.ID, &OpStatus{
				Cancelled:          true,
				Processed:          true,
				Message:            "cancelled",
				GalleryElementName: op.GalleryElementName,
			})
			return op.Context.Err()
		default:
		}
	}

	// Parse a complete disk snapshot. LoadModelConfigsFromPath is additive on
	// an existing loader, so using it directly would retain a just-deleted
	// model and could preload artifacts for a config that no longer exists.
	authoritative := config.NewModelConfigLoader(systemState.Model.ModelsPath)
	err = authoritative.LoadModelConfigsFromPathStrict(systemState.Model.ModelsPath, g.appConfig.ToConfigLoaderOptions()...)
	if err != nil {
		return err
	}
	merged := config.MergeDirectorySnapshot(cl.GetAllModelsConfigs(), authoritative.GetAllModelsConfigs(), systemState.Model.ModelsPath)
	if op.Delete {
		merged = preserveUnchangedConfigs(priorConfigs, merged)
	}
	cl.ReplaceModelConfigs(merged)

	// Lifecycle publication is the irreversible boundary. File mutation,
	// authoritative parsing and loader replacement have all completed, so no
	// later failure can roll local configuration back behind an accepted
	// registry revision.
	if op.Delete && g.modelRevisionLifecycle != nil {
		pending, lifecycleErr := g.modelRevisionLifecycle.ApplyConfigRevisions(operationCtx, []config.ModelConfigRevisionTransition{{
			ModelName: op.GalleryElementName, ConfigRevision: configRevision, Disabled: true,
		}})
		if lifecycleErr != nil {
			return lifecycleErr
		}
		if pending > 0 {
			xlog.Warn("Model deletion continuing with exact cleanup pending", "model", op.GalleryElementName, "configRevision", configRevision, "pendingCleanup", pending)
		}
	}
	deleteCommitted = true

	// Tell peer replicas to refresh their own ModelConfigLoader. The
	// authoritative replacement above already covered THIS replica; without
	// this broadcast a chat completion routed by the load balancer to a peer
	// would fail to find a model just installed.
	//
	// Publish before the preload below. This replica already lists the new
	// set, and the preload walks every installed model (remote HEAD requests,
	// checksums of existing files), which can take minutes on a large models
	// directory. Publishing after it left peers behind for that long, and a
	// failed or cancelled preload never published at all.
	op2 := "install"
	if op.Delete {
		op2 = "delete"
	}
	g.publishCacheInvalidate(messaging.SubjectCacheInvalidateModels, messaging.CacheInvalidateEvent{
		Element:        op.GalleryElementName,
		Op:             op2,
		ConfigRevision: configRevision,
	})

	// Deleting a model introduces no new files or configs to acquire, so skip
	// preloading unrelated remaining models (which would otherwise re-verify
	// SHA-256 checksums and remote artifacts across the entire models directory).
	if !op.Delete {
		// The configuration change is committed and announced, so a preload
		// failure no longer rolls it back: it is reported on the operation as an
		// error, and the model stays listed on every replica, as it does on this one.
		if err := cl.PreloadWithContext(operationCtx, systemState.Model.ModelsPath); err != nil {
			return fmt.Errorf("model configuration applied, but preloading model files failed: %w", err)
		}
	}

	legacyCoalescer.Close()
	g.UpdateStatus(op.ID,
		&OpStatus{
			Deletion:           op.Delete,
			Processed:          true,
			GalleryElementName: op.GalleryElementName,
			Message:            MessageCompleted,
			Progress:           100,
			Cancellable:        false})

	return incompleteDelete
}

// preserveUnchangedConfigs keeps the in-memory ModelConfig for any model whose
// persisted revision matches the disk snapshot, so skipping PreloadWithContext
// on delete does not discard resolved fields (such as preloaded URL filenames)
// on unrelated, unchanged models.
func preserveUnchangedConfigs(prior, snapshot []config.ModelConfig) []config.ModelConfig {
	if len(prior) == 0 {
		return snapshot
	}
	byName := make(map[string]config.ModelConfig, len(prior))
	for _, cfg := range prior {
		if cfg.PersistedConfigRevision() != "" {
			byName[cfg.Name] = cfg
		}
	}
	if len(byName) == 0 {
		return snapshot
	}
	out := make([]config.ModelConfig, len(snapshot))
	for i, cfg := range snapshot {
		if prev, ok := byName[cfg.Name]; ok && prev.PersistedConfigRevision() == cfg.PersistedConfigRevision() {
			out[i] = prev
		} else {
			out[i] = cfg
		}
	}
	return out
}

// modelUpgradeHandler runs a model upgrade operation through the
// ModelUpgrader. The upgrade reads and writes the model config itself, and
// tells the frontends to read it again, so this handler does not reload.
// The operation can be cancelled while it checks and downloads; once the
// model is stopped it runs to the end (confirmed or rolled back).
func (g *GalleryService) modelUpgradeHandler(op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig]) error {
	upgrader := g.getModelUpgrader()
	if upgrader == nil {
		return errors.New("model upgrades are not available on this server")
	}
	// No duplicate check on the operation records here: their 30-minute
	// window let a second upgrade start beside a long download. The upgrader
	// takes the per-model lock (an advisory lock in a cluster) and refuses a
	// second upgrade of the model with ErrBusy, for as long as the first runs.
	ctx := op.Context
	if ctx == nil {
		ctx = context.Background()
	}
	opts := ModelUpgradeOptions{}
	if op.ModelUpgrade != nil {
		opts = *op.ModelUpgrade
	}
	message := "upgrading model: %s"
	if op.Rollback {
		message = "rolling back model: %s"
	}
	g.UpdateStatus(op.ID, &OpStatus{Message: fmt.Sprintf(message, op.GalleryElementName), Upgrade: true,
		GalleryElementName: op.GalleryElementName, Cancellable: true})
	err := upgrader.UpgradeModel(ctx, op.ID, op.GalleryElementName, opts, func(s *OpStatus) {
		s.Upgrade = true
		s.GalleryElementName = op.GalleryElementName
		g.UpdateStatus(op.ID, s)
	})
	if err != nil {
		if op.Context != nil && errors.Is(err, op.Context.Err()) {
			g.UpdateStatus(op.ID, &OpStatus{Cancelled: true, Processed: true, Upgrade: true, Message: "cancelled", GalleryElementName: op.GalleryElementName})
		}
		return err
	}
	g.UpdateStatus(op.ID, &OpStatus{Processed: true, Upgrade: true, GalleryElementName: op.GalleryElementName,
		Message: MessageCompleted, Progress: 100})
	return nil
}

type savedModelConfigFile struct {
	data []byte
	mode os.FileMode
}

type modelConfigFilesSnapshot struct {
	dir   string
	files map[string]savedModelConfigFile
}

func isModelConfigMetadata(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

func snapshotModelConfigFiles(dir string) (*modelConfigFilesSnapshot, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("snapshot model configuration: %w", err)
	}
	snapshot := &modelConfigFilesSnapshot{dir: dir, files: map[string]savedModelConfigFile{}}
	for _, entry := range entries {
		if entry.IsDir() || !isModelConfigMetadata(entry.Name()) {
			continue
		}
		data, mode, err := safefile.ReadRegularAt(dir, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("snapshot model configuration metadata %q: %w", entry.Name(), err)
		}
		snapshot.files[entry.Name()] = savedModelConfigFile{data: data, mode: mode}
	}
	return snapshot, nil
}

func (s *modelConfigFilesSnapshot) restore() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var restoreErr error
	for _, entry := range entries {
		if entry.IsDir() || !isModelConfigMetadata(entry.Name()) {
			continue
		}
		if _, exists := s.files[entry.Name()]; exists {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			restoreErr = errors.Join(restoreErr, err)
		}
	}
	for name, file := range s.files {
		if err := writeRestoredConfigFile(filepath.Join(s.dir, name), file.data, file.mode); err != nil {
			restoreErr = errors.Join(restoreErr, err)
		}
	}
	return restoreErr
}

func writeRestoredConfigFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".model-config-restore-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func installModelFromRemoteConfig(ctx context.Context, systemState *system.SystemState, modelLoader *model.ModelLoader, req gallery.GalleryModel, downloadStatus func(string, string, string, float64), enforceScan, automaticallyInstallBackend bool, backendGalleries []config.Gallery, requireBackendIntegrity bool, options ...gallery.InstallOption) error {
	config, err := gallery.GetGalleryConfigFromURLWithContext[gallery.ModelConfig](ctx, req.URL, systemState.Model.ModelsPath)
	if err != nil {
		return err
	}

	config.Files = append(config.Files, req.AdditionalFiles...)

	installedModel, err := gallery.InstallModel(ctx, systemState, req.Name, &config, req.Overrides, downloadStatus, enforceScan, options...)
	if err != nil {
		return err
	}

	if automaticallyInstallBackend && installedModel.Backend != "" {
		if err := gallery.InstallBackendFromGallery(ctx, backendGalleries, systemState, modelLoader, installedModel.Backend, downloadStatus, false, requireBackendIntegrity); err != nil {
			return err
		}
	}

	return nil
}

type galleryModel struct {
	gallery.GalleryModel `yaml:",inline"` // https://github.com/go-yaml/yaml/issues/63
	ID                   string           `json:"id"`
	// Variant pins the install to one of the entry's declared variants. Empty
	// means auto-select.
	Variant string `json:"variant,omitempty" yaml:"variant,omitempty"`
}

// localConfigPresent reports whether a model of that name is already configured
// in the models directory. ExistsInModelPath answers for a file of exactly that
// name; a config is the name plus a YAML extension (or a directory holding one).
func localConfigPresent(modelLoader *model.ModelLoader, name string) bool {
	if modelLoader == nil || name == "" {
		return false
	}
	for _, candidate := range []string{name, name + ".yaml", name + ".yml", filepath.Join(name, name+".yaml")} {
		if modelLoader.ExistsInModelPath(candidate) {
			return true
		}
	}
	return false
}

func processRequests(systemState *system.SystemState, modelLoader *model.ModelLoader, enforceScan, automaticallyInstallBackend bool, galleries []config.Gallery, backendGalleries []config.Gallery, requests []galleryModel, requireBackendIntegrity bool, options ...gallery.InstallOption) error {
	ctx := context.Background()
	var err error
	for _, r := range requests {
		utils.ResetDownloadTimers()
		if r.ID == "" {
			err = installModelFromRemoteConfig(ctx, systemState, modelLoader, r.GalleryModel, utils.DisplayDownloadFunction, enforceScan, automaticallyInstallBackend, backendGalleries, requireBackendIntegrity, options...)

		} else {
			// Cloned rather than appended to in place: `options` is shared by
			// every request in the batch, so appending would leak one request's
			// pin onto the next request that reuses the same backing array.
			requestOptions := options
			if r.Variant != "" {
				requestOptions = append(slices.Clone(options), gallery.WithVariant(r.Variant))
			}
			err = gallery.InstallModelFromGallery(
				ctx, galleries, backendGalleries, systemState, modelLoader, r.ID, r.GalleryModel, utils.DisplayDownloadFunction, enforceScan, automaticallyInstallBackend, requireBackendIntegrity, requestOptions...)
			// PRELOAD_MODELS also names models configured locally (a hand-
			// written config, a backend that has no gallery entry). The gallery
			// is asked first, so an installed gallery model still gets missing
			// files and backends back. Only a name the gallery does not know is
			// left to the loader.
			if r.Variant == "" && errors.Is(err, gallery.ErrModelNotFound) && localConfigPresent(modelLoader, r.ID) {
				xlog.Debug("Preload: not in a gallery and already configured, nothing to install", "model", r.ID)
				err = nil
			}
		}
	}
	return err
}

func ApplyGalleryFromFile(systemState *system.SystemState, modelLoader *model.ModelLoader, enforceScan, automaticallyInstallBackend bool, galleries []config.Gallery, backendGalleries []config.Gallery, s string, requireBackendIntegrity bool, options ...gallery.InstallOption) error {
	dat, err := os.ReadFile(s)
	if err != nil {
		return err
	}
	var requests []galleryModel

	if err := yaml.Unmarshal(dat, &requests); err != nil {
		return err
	}

	return processRequests(systemState, modelLoader, enforceScan, automaticallyInstallBackend, galleries, backendGalleries, requests, requireBackendIntegrity, options...)
}

func ApplyGalleryFromString(systemState *system.SystemState, modelLoader *model.ModelLoader, enforceScan, automaticallyInstallBackend bool, galleries []config.Gallery, backendGalleries []config.Gallery, s string, requireBackendIntegrity bool, options ...gallery.InstallOption) error {
	var requests []galleryModel
	err := json.Unmarshal([]byte(s), &requests)
	if err != nil {
		return fmt.Errorf("invalid PRELOAD_MODELS/--preload-models value: expected a JSON array of model requests: %w", err)
	}
	if requests == nil {
		return fmt.Errorf("invalid PRELOAD_MODELS/--preload-models value: expected a JSON array of model requests")
	}

	return processRequests(systemState, modelLoader, enforceScan, automaticallyInstallBackend, galleries, backendGalleries, requests, requireBackendIntegrity, options...)
}
