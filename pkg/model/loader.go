package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/pkg/diagnostics"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"

	"github.com/mudler/xlog"
)

// new idea: what if we declare a struct of these here, and use a loop to check?

// TODO: Split ModelLoader and TemplateLoader? Just to keep things more organized. Left together to share a mutex until I look into that. Would split if we separate directories for .bin/.yaml and .tmpl
// ModelUnloadHook is called when a model is about to be unloaded.
// The model name is passed as the argument.
type ModelUnloadHook func(modelName string)

// RemoteModelUnloader handles unloading models from remote backend nodes.
// In distributed mode, this is implemented by the SmartRouter.
// ShutdownModel calls the remote unloader even when a local process exists so
// one request stops every placement in a mixed local and distributed fleet.
type RemoteModelUnloader interface {
	UnloadRemoteModel(modelName string) error
}

// RemoteModelContextUnloader is the optional cancellation/force extension used
// by distributed workers. Keeping it separate preserves compatibility with
// existing RemoteModelUnloader implementations.
type RemoteModelContextUnloader interface {
	UnloadRemoteModelContext(ctx context.Context, modelName string, force bool) error
}

// RemoteModelPresenceChecker reports whether any node in the cluster currently
// holds the model.
//
// Unloading is deliberately idempotent: UnloadRemoteModel succeeds when no node
// has the model, because cleanup paths (model deletion, config edits, watchdog
// eviction) legitimately run against an already-unloaded model and must not
// fail. That makes the unload result unable to distinguish "stopped it" from
// "there was nothing to stop", so the one caller that needs the distinction —
// ShutdownModel, which must report 404 rather than a misleading success for a
// model loaded nowhere — asks separately, before unloading.
type RemoteModelPresenceChecker interface {
	HasRemoteModel(ctx context.Context, modelName string) (bool, error)
}

// ModelRouter is a callback that routes model loading to a remote node
// instead of starting a local process. When set on the ModelLoader,
// grpcModel() will delegate to this function before attempting local loading.
type ModelRouter func(ctx context.Context, backend, modelID, modelName, modelFile string,
	configRevision string, opts *pb.ModelOptions, parallel bool) (*Model, error)

// BackendLoadEvent describes one actual backend load attempt: a backend
// process spawn (or remote-address attach) followed by its LoadModel RPC. A
// load whose options cannot be completed is reported too, as a failure with no
// BackendURI.
// Cache hits and loads coalesced onto another goroutine's in-flight attempt
// never produce an event, so observers see real loads only. Distributed-mode
// routing is excluded too: there grpcModel runs per inference request and the
// worker node owns the actual load.
type BackendLoadEvent struct {
	ModelID   string
	ModelName string
	// Backend is the alias-resolved backend string (e.g. "parakeet-cpp").
	Backend string
	// BackendURI is the resolved runtime serving the load: the installed
	// backend's launcher path (which names the variant directory) or a
	// remote gRPC address. This is what identifies WHICH build served the
	// model — a stale installed backend is invisible in the model config
	// but obvious here.
	BackendURI string
	Duration   time.Duration
	Err        error
}

type inFlightLoad struct {
	done  chan struct{}
	model *Model
	err   error
}

// loadWaitCanceledError marks an error returned because the caller's context
// ended before a local cold load started or while waiting for it to finish.
// Unwrapping yields the underlying context error so callers still match
// context.Canceled / context.DeadlineExceeded, while backendLoader can tell a
// detached caller abort apart from a real backend load failure.
type loadWaitCanceledError struct {
	err error
}

func (e *loadWaitCanceledError) Error() string { return e.err.Error() }
func (e *loadWaitCanceledError) Unwrap() error { return e.err }

type ModelLoader struct {
	ModelPath                string
	mu                       sync.Mutex
	store                    ModelStore
	loading                  map[string]*inFlightLoad // tracks models currently being loaded
	operations               *modelOperationLocks
	wd                       *WatchDog
	usage                    UsageRecorder
	externalBackends         map[string]string
	lruEvictionMaxRetries    int           // Maximum number of retries when waiting for busy models
	lruEvictionRetryInterval time.Duration // Interval between retries when waiting for busy models
	// modelSwapDisabled stops the loader from unloading a model to make
	// room for another. Stored negated so the zero value keeps swap on.
	modelSwapDisabled     bool
	onUnloadHooks         []ModelUnloadHook
	loadObserver          func(BackendLoadEvent)
	loadLifecycleObserver func(BackendLoadEvent) (func(BackendLoadEvent), error)
	remoteUnloader        RemoteModelUnloader
	modelRouter           ModelRouter // distributed mode: route to remote node
	// retiring holds the models whose local process is being stopped because
	// a worker serves them again. See retireLocalCopy.
	retiring              sync.Map
	backendLogs           *BackendLogStore
	backendLoggingEnabled atomic.Bool
	// stoppingProcs marks backend processes that LocalAI is stopping on
	// purpose (model unload / graceful shutdown), keyed by the
	// *process.Process pointer. The exit-watcher goroutine in startProcess
	// consults it to decide whether an exit is an expected stop or a crash —
	// the exit code can't, since a child killed by our own SIGTERM/SIGKILL
	// reports -1, indistinguishable from a signal-induced crash. The value is
	// the StopReason.
	stoppingProcs sync.Map
	// shuttingDown is set once LocalAI was told to end.
	shuttingDown atomic.Bool
	// processRuntimes keeps the owned state/scratch directory alive until the
	// loader has consumed any exit diagnostics. The exit watcher removes the
	// potentially large scratch contents immediately.
	processRuntimes sync.Map
	// loadFailures records, per modelID, the cooldown window applied after a
	// failed load so that a client repeatedly polling a broken model does not
	// spawn (and leak) a fresh backend process on every request. Guarded by mu.
	loadFailures            map[string]*loadFailureState
	loadFailureBaseCooldown time.Duration // first cooldown after a failure
	loadFailureMaxCooldown  time.Duration // cap for the exponential backoff
	// blockedLoads are the models whose loads are refused while their files
	// change (a model upgrade). Guarded by mu.
	blockedLoads map[string]bool
	// backendEnv gives environment entries that the node sets on every
	// backend process it starts (see SetBackendEnv). Guarded by mu.
	backendEnv func() map[string]string

	// hiddenOutput hides the backend output of zero-retention requests
	// (see HideBackendOutput).
	hiddenOutput hiddenOutput
}

// loadFailureState tracks consecutive load failures for a single modelID and
// the instant at which its cooldown window expires.
type loadFailureState struct {
	consecutive   int
	cooldownUntil time.Time
	// backendMissing records that the last failure was a backend that is not
	// installed, so a caller can tell the user to install it instead of waiting.
	backendMissing bool
	// outdatedBackend names the backend that refused the model because it is
	// too old for it, so a caller can tell the user to update that backend.
	outdatedBackend string
}

// LoadFailedHeader is set on an HTTP answer that refuses a request because the
// last load of the model failed. A caller in this process reads it to end its
// work with the reason instead of waiting for a load that keeps failing.
const LoadFailedHeader = "X-Localai-Model-Load-Failed"

// CloudAuthorizationHeader identifies a model whose administrator must reconnect it.
const CloudAuthorizationHeader = "X-LocalAI-Cloud-Authorization-Required"

// UpstreamStatusHeader is set on an HTTP answer that a cloud-proxy model relays
// from its upstream error. It tells a caller in this process that the status
// belongs to the upstream, not to LocalAI: a 403 there is a refused key, not a
// user who may not use the model.
const UpstreamStatusHeader = "X-Localai-Upstream-Status"

// LoadCauseHeader accompanies LoadFailedHeader when the cause is known. Its
// value is LoadCauseBackendMissing, the only cause a caller can act on.
const (
	LoadCauseHeader         = "X-Localai-Model-Load-Cause"
	LoadCauseBackendMissing = "backend-missing"
	// LoadCauseBackendOutdated says the backend is too old for the model. The
	// name of the backend is in LoadBackendHeader.
	LoadCauseBackendOutdated = "backend-outdated"
	LoadBackendHeader        = "X-Localai-Model-Load-Backend"
)

// ModelLoadCooldownError is returned when a model load is skipped because a
// recent attempt failed and the per-model cooldown window has not yet elapsed.
// The HTTP layer maps it to 503 with a Retry-After header so a polling client
// backs off instead of triggering a fresh backend start on every request.
type ModelLoadCooldownError struct {
	ModelID    string
	RetryAfter time.Duration
	// BackendMissing is true when the failure that armed the cooldown was a
	// backend that is not installed.
	BackendMissing bool
	// OutdatedBackend is the backend that was too old for the model, when
	// that was the failure that armed the cooldown.
	OutdatedBackend string
}

func (e *ModelLoadCooldownError) Error() string {
	return fmt.Sprintf("model %q load is in cooldown after a recent failure; retry after %s",
		e.ModelID, e.RetryAfter.Round(time.Second))
}

// ErrModelSwapDisabled is the sentinel of ModelSwapDisabledError, for
// errors.Is checks.
var ErrModelSwapDisabled = errors.New("model swap is disabled and no room is free")

// ModelSwapDisabledError is returned when a load needs another model unloaded
// (the active model limit is reached or a concurrency group is held) and
// model swap is off. The HTTP layer maps it to 503 with a Retry-After header:
// room may free up when a model goes idle and the watchdog unloads it.
type ModelSwapDisabledError struct {
	ModelID    string
	RetryAfter time.Duration
}

func (e *ModelSwapDisabledError) Error() string {
	return fmt.Sprintf("cannot load model %q: %s; retry after %s",
		e.ModelID, ErrModelSwapDisabled, e.RetryAfter.Round(time.Second))
}

func (e *ModelSwapDisabledError) Is(target error) bool { return target == ErrModelSwapDisabled }

// RetryLater marks the refusal as a wait, not a fault of the request.
func (e *ModelSwapDisabledError) RetryLater() bool { return true }

// ModelLoadsBlockedError is returned when a load is refused because the
// model's files are being replaced (a model upgrade). The HTTP layer maps it
// to 503 with a Retry-After header.
type ModelLoadsBlockedError struct {
	ModelID string
}

func (e *ModelLoadsBlockedError) Error() string {
	return fmt.Sprintf("model %q is being upgraded and cannot be loaded now; retry shortly", e.ModelID)
}

// BlockLoads refuses every new load of modelID until UnblockLoads. A model
// upgrade blocks the loads between stopping the model and switching its
// files: a load in that window would start the old version, and the load
// check of the upgrade would then find it running. It does not stop a model
// that runs; the caller does.
//
// A load that passed the check before the flag was set still runs and would
// register the old version after the caller stopped it. BlockLoads therefore
// waits for the loads in flight to end: every load holds the shared
// operation lock of its model, and taking and releasing the exclusive lock
// returns only when they are gone.
func (ml *ModelLoader) BlockLoads(modelID string) {
	ml.mu.Lock()
	if ml.blockedLoads == nil {
		ml.blockedLoads = map[string]bool{}
	}
	ml.blockedLoads[modelID] = true
	ml.mu.Unlock()

	ml.operations.acquire(modelID, true)()
}

// UnblockLoads ends BlockLoads. It does nothing for a model that is not
// blocked.
func (ml *ModelLoader) UnblockLoads(modelID string) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	delete(ml.blockedLoads, modelID)
}

// NewModelLoader creates a new ModelLoader instance.
// LRU eviction is now managed through the WatchDog component.
func NewModelLoader(system *system.SystemState) *ModelLoader {
	nml := &ModelLoader{
		ModelPath:                system.Model.ModelsPath,
		store:                    NewInMemoryModelStore(),
		loading:                  make(map[string]*inFlightLoad),
		operations:               newModelOperationLocks(),
		externalBackends:         make(map[string]string),
		lruEvictionMaxRetries:    30,              // Default: 30 retries
		lruEvictionRetryInterval: 1 * time.Second, // Default: 1 second
		backendLogs:              NewBackendLogStore(1000),
		loadFailures:             make(map[string]*loadFailureState),
		loadFailureBaseCooldown:  10 * time.Second, // Default: 10s after the first failure
		loadFailureMaxCooldown:   5 * time.Minute,  // Default cap for the backoff
	}

	return nml
}

// SetLoadFailureCooldown configures the per-model load-failure backoff. base is
// the cooldown applied after the first failure; it doubles on each consecutive
// failure up to max. base is authoritative (base <= 0 disables the cooldown
// entirely); max only overrides the current cap when > 0.
func (ml *ModelLoader) SetLoadFailureCooldown(base, max time.Duration) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	if base < 0 {
		base = 0
	}
	ml.loadFailureBaseCooldown = base
	if max > 0 {
		ml.loadFailureMaxCooldown = max
	}
	if ml.loadFailureMaxCooldown < ml.loadFailureBaseCooldown {
		ml.loadFailureMaxCooldown = ml.loadFailureBaseCooldown
	}
}

type explicitLoadKey struct{}

// WithExplicitLoad marks a load that an administrator or the server itself asked
// for by name. It ignores the cooldown after a failure: the cooldown holds back
// clients that keep polling a broken model, and a person who repaired the model
// must not have to wait for it.
func WithExplicitLoad(ctx context.Context) context.Context {
	return context.WithValue(ctx, explicitLoadKey{}, true)
}

func isExplicitLoad(ctx context.Context) bool {
	explicit, _ := ctx.Value(explicitLoadKey{}).(bool)
	return explicit
}

// cooldownRemaining returns how long the modelID's load cooldown still has to
// run, or 0 if there is none. Callers must hold ml.mu.
func (ml *ModelLoader) cooldownRemaining(modelID string) (time.Duration, bool, string) {
	st := ml.loadFailures[modelID]
	if st == nil {
		return 0, false, ""
	}
	if remaining := time.Until(st.cooldownUntil); remaining > 0 {
		return remaining, st.backendMissing, st.outdatedBackend
	}
	return 0, false, ""
}

// recordLoadFailure grows the modelID's consecutive-failure count and arms the
// next cooldown window using exponential backoff capped at loadFailureMaxCooldown.
func (ml *ModelLoader) recordLoadFailure(modelID string, cause error) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	if ml.loadFailureBaseCooldown <= 0 {
		return // cooldown disabled
	}
	st := ml.loadFailures[modelID]
	if st == nil {
		st = &loadFailureState{}
		ml.loadFailures[modelID] = st
	}
	st.consecutive++
	st.backendMissing = errors.Is(cause, ErrBackendNotFound)
	st.outdatedBackend = OutdatedBackendOf(cause)
	// base * 2^(consecutive-1), clamped. Cap the shift to avoid overflowing
	// the Duration; anything past the cap collapses to loadFailureMaxCooldown.
	shift := st.consecutive - 1
	if shift > 20 {
		shift = 20
	}
	backoff := ml.loadFailureBaseCooldown * (1 << shift)
	if backoff <= 0 || backoff > ml.loadFailureMaxCooldown {
		backoff = ml.loadFailureMaxCooldown
	}
	st.cooldownUntil = time.Now().Add(backoff)
}

// clearLoadFailure resets the modelID's failure state after a successful load.
// Callers must hold ml.mu.
func (ml *ModelLoader) clearLoadFailure(modelID string) {
	delete(ml.loadFailures, modelID)
}

// GetLoadingCount returns the number of models currently being loaded
func (ml *ModelLoader) GetLoadingCount() int {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return len(ml.loading)
}

// LoadingModelIDs returns the IDs of the models that are being loaded now.
func (ml *ModelLoader) LoadingModelIDs() []string {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ids := make([]string, 0, len(ml.loading))
	for id := range ml.loading {
		ids = append(ids, id)
	}
	return ids
}

// OnModelUnload registers a hook that is called when a model is unloaded.
func (ml *ModelLoader) OnModelUnload(hook ModelUnloadHook) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.onUnloadHooks = append(ml.onUnloadHooks, hook)
}

// UsageRecorder remembers which models are used, so that something can later
// tell which ones have not been used for a long time. The loader is the one
// place every request passes through to reach a model, so it calls Touch there.
// Touch must not block.
type UsageRecorder interface {
	Touch(modelName string)
	Forget(modelName string)
}

// SetUsageRecorder sets the recorder that Load updates on every call.
func (ml *ModelLoader) SetUsageRecorder(r UsageRecorder) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.usage = r
}

// ForgetModelUsage drops the usage record of modelName, if a recorder is set.
// Call it when the model is deleted.
func (ml *ModelLoader) ForgetModelUsage(modelName string) {
	ml.mu.Lock()
	r := ml.usage
	ml.mu.Unlock()
	if r != nil {
		r.Forget(modelName)
	}
}

func (ml *ModelLoader) touchModelUsage(modelName string) {
	ml.mu.Lock()
	r := ml.usage
	ml.mu.Unlock()
	if r != nil {
		r.Touch(modelName)
	}
}

func (ml *ModelLoader) SetWatchDog(wd *WatchDog) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.wd = wd
}

// SetLoadObserver registers a callback fired after every actual backend load
// attempt, successful or not. See BackendLoadEvent for what counts as one.
func (ml *ModelLoader) SetLoadObserver(obs func(BackendLoadEvent)) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.loadObserver = obs
}

func (ml *ModelLoader) notifyLoadObserver(ev BackendLoadEvent) {
	ml.mu.Lock()
	obs := ml.loadObserver
	ml.mu.Unlock()
	if obs != nil {
		obs(ev)
	}
}

// SetLoadLifecycleObserver registers a begin callback whose returned function
// is invoked when the same real backend load attempt finishes.
func (ml *ModelLoader) SetLoadLifecycleObserver(obs func(BackendLoadEvent) (func(BackendLoadEvent), error)) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.loadLifecycleObserver = obs
}

func (ml *ModelLoader) notifyLoadStarted(ev BackendLoadEvent) (func(BackendLoadEvent), error) {
	ml.mu.Lock()
	obs := ml.loadLifecycleObserver
	ml.mu.Unlock()
	if obs == nil {
		return nil, nil
	}
	return obs(ev)
}

// SetRemoteUnloader sets the handler for unloading models on remote nodes.
// In distributed mode, this should be set to the SmartRouter adapter.
func (ml *ModelLoader) SetRemoteUnloader(u RemoteModelUnloader) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.remoteUnloader = u
}

// SetModelRouter sets the distributed model router callback.
// When set, grpcModel() will delegate to this function before attempting local loading.
func (ml *ModelLoader) SetModelRouter(r ModelRouter) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.modelRouter = r
}

// SetModelStore replaces the default in-memory model store.
// In distributed mode this is called with a DistributedModelStore.
func (ml *ModelLoader) SetModelStore(s ModelStore) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.store = s
}

// ModelStore returns the model store in use.
func (ml *ModelLoader) ModelStore() ModelStore {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.store
}

func (ml *ModelLoader) GetWatchDog() *WatchDog {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.wd
}

func (ml *ModelLoader) BackendLogs() *BackendLogStore {
	return ml.backendLogs
}

// SetBackendEnv sets a function that gives environment entries for every
// backend process this loader starts, read at each start so a runtime setting
// applies to the next start. A key with an empty value is removed from the
// environment the process inherits, so the node decides it alone. The entries
// win over the environment of the model configuration.
func (ml *ModelLoader) SetBackendEnv(fn func() map[string]string) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.backendEnv = fn
}

func (ml *ModelLoader) nodeBackendEnv() map[string]string {
	ml.mu.Lock()
	fn := ml.backendEnv
	ml.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// withNodeEnv applies the node entries to env: every inherited or earlier
// entry of a node key is dropped, and the keys with a value are appended.
func withNodeEnv(env []string, node map[string]string) []string {
	if len(node) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+len(node))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, ok := node[key]; ok {
			continue
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(node))
	for k := range node {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := node[k]; v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func (ml *ModelLoader) SetBackendLoggingEnabled(enabled bool) {
	ml.backendLoggingEnabled.Store(enabled)
}

func (ml *ModelLoader) BackendLoggingEnabled() bool {
	return ml.backendLoggingEnabled.Load()
}

// SetModelSwap turns model swap on or off. With swap off, a load that needs
// room waits for the LRU retry window and then fails with a
// ModelSwapDisabledError; no other model is unloaded for it.
func (ml *ModelLoader) SetModelSwap(enabled bool) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.modelSwapDisabled = !enabled
}

// ModelSwapEnabled reports whether a load may unload other models.
func (ml *ModelLoader) ModelSwapEnabled() bool {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return !ml.modelSwapDisabled
}

// SetLRUEvictionRetrySettings updates the LRU eviction retry settings
func (ml *ModelLoader) SetLRUEvictionRetrySettings(maxRetries int, retryInterval time.Duration) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.lruEvictionMaxRetries = maxRetries
	ml.lruEvictionRetryInterval = retryInterval
}

func (ml *ModelLoader) ExistsInModelPath(s string) bool {
	if utils.ValidateModelFile(s) != nil {
		return false
	}
	return utils.ExistsInPath(ml.ModelPath, s)
}

func (ml *ModelLoader) SetExternalBackend(name, uri string) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.externalBackends[name] = uri
}

func (ml *ModelLoader) DeleteExternalBackend(name string) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	delete(ml.externalBackends, name)
}

func (ml *ModelLoader) GetExternalBackend(name string) string {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.externalBackends[name]
}

func (ml *ModelLoader) GetAllExternalBackends(o *Options) map[string]string {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	backends := make(map[string]string)
	maps.Copy(backends, ml.externalBackends)
	if o != nil {
		maps.Copy(backends, o.externalBackends)
	}
	return backends
}

var knownFilesToSkip []string = []string{
	"MODEL_CARD",
	"README",
	"README.md",
}

var knownModelsNameSuffixToSkip []string = []string{
	".tmpl",
	".keep",
	".yaml",
	".yml",
	".json",
	".txt",
	".pt",
	".onnx",
	".md",
	".ds_store",
	".",
	".safetensors",
	".bin",
	".gguf",
	".ggml",
	".ckpt",
	".zip",
	".tag",
	".bak",
	".partial",
	".tar.gz",
	".tar.bz2",
	".sha256",
}

func (ml *ModelLoader) ListFilesInModelPath() ([]string, error) {
	return ml.ListFilesInModelPathContext(context.Background())
}

// ListFilesInModelPathContext preserves discovery behavior while observing the caller's phases.
func (ml *ModelLoader) ListFilesInModelPathContext(ctx context.Context) ([]string, error) {
	return ml.listFilesInModelPathContext(ctx, os.ReadDir)
}

// The operation seam is call-local: no request or filesystem hooks live on shared state.
func (ml *ModelLoader) listFilesInModelPathContext(ctx context.Context, readDir func(string) ([]os.DirEntry, error)) ([]string, error) {
	observed := diagnostics.Enabled(ctx)
	var start time.Time
	if observed {
		start = time.Now()
	}
	files, err := readDir(ml.ModelPath)
	if observed {
		elapsed := time.Since(start)
		outcome := diagnostics.OutcomeOK
		if err != nil {
			outcome = diagnostics.OutcomeError
		}
		diagnostics.Record(ctx, diagnostics.PhaseFSEnumeration, elapsed, outcome, 1)
	}
	if err != nil {
		return []string{}, err
	}

	end := diagnostics.Begin(ctx, diagnostics.PhaseLooseFilter)
	models := []string{}
FILE:
	for _, file := range files {

		for _, skip := range knownFilesToSkip {
			if strings.EqualFold(file.Name(), skip) {
				continue FILE
			}
		}

		// Skip templates, YAML, .keep, .json, .DS_Store, and other non-model files.
		// Use case-insensitive matching so e.g. CACHEDIR.TAG is caught by ".tag".
		lowerName := strings.ToLower(file.Name())
		for _, skip := range knownModelsNameSuffixToSkip {
			if strings.HasSuffix(lowerName, skip) {
				continue FILE
			}
		}
		// Skip backup files created by LocalAI or huggingface_hub (e.g. model.yaml.bak-pre-gpumem072).
		if strings.Contains(lowerName, ".bak") {
			continue FILE
		}

		// Skip directories
		if file.IsDir() {
			continue
		}

		models = append(models, file.Name())
	}

	end(diagnostics.OutcomeOK, len(files))
	return models, nil
}

func (ml *ModelLoader) ListLoadedModels() []*Model {
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()

	models := []*Model{}
	store.Range(func(_ string, m *Model) bool {
		models = append(models, m)
		return true
	})

	return models
}

func (ml *ModelLoader) LoadModel(modelID, modelName string, loader func(string, string, string) (*Model, error)) (*Model, error) {
	return ml.LoadModelWithFile(modelID, modelName, modelName, loader)
}

func (ml *ModelLoader) LoadModelWithFile(modelID, modelName, modelFileName string, loader func(string, string, string) (*Model, error)) (*Model, error) {
	return ml.loadModelWithFileContext(context.Background(), modelID, modelName, modelFileName, loader, false)
}

func (ml *ModelLoader) loadModelWithFileContext(ctx context.Context, modelID, modelName, modelFileName string, loader func(string, string, string) (*Model, error), local bool) (*Model, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if modelFileName == "" {
		modelFileName = modelName
	}
	if err := utils.ValidateModelFile(modelFileName); err != nil {
		return nil, err
	}
	release, err := ml.operations.acquireContext(ctx, modelID, false)
	if err != nil {
		return nil, &loadWaitCanceledError{err: err}
	}
	return ml.loadModel(ctx, modelID, modelName, modelFileName, loader, true, release, local)
}

// loadModel is the implementation behind LoadModelWithFile. checkCooldown gates fresh,
// independent load triggers behind the per-model failure cooldown; it is set to
// false for the coalesced retry of an in-flight burst (a follower whose leader
// just failed), which is not a new trigger and should still get its one retry.
//
// release is the shared per-model operation lock acquired by the caller; loadModel
// owns it and releases it unless it transfers ownership to a detached local load
// goroutine or a recursive follower retry.
//
// local marks a load that a distributed frontend runs on this machine (see
// Load). It takes the single-node path below, where a store entry without a
// process, the stub of a worker replica, does not count as loaded.
func (ml *ModelLoader) loadModel(ctx context.Context, modelID, modelName, modelFileName string, loader func(string, string, string) (*Model, error), checkCooldown bool, release func(), local bool) (*Model, error) {
	defer func() {
		if release != nil {
			release()
		}
	}()

	ml.mu.Lock()
	distributed := ml.modelRouter != nil
	blocked := ml.blockedLoads[modelID]
	ml.mu.Unlock()
	if blocked {
		return nil, &ModelLoadsBlockedError{ModelID: modelID}
	}

	if distributed && !local {
		// Distributed mode: SmartRouter must run per inference request so
		// PickBestReplica (core/services/nodes/replicapicker.go) picks the
		// least-loaded replica each time. The cached *Model returned from a
		// previous call holds a client wrapper bound to one (nodeID,
		// replicaIndex), so reusing it pins every subsequent request to the
		// node that won the very first pick — defeating per-replica load
		// balancing. Bypass the cache and the loading-coalesce map; the
		// router does its own coalescing for first-time loads (advisory DB
		// lock + singleflight on backend.install RPC), so concurrent first
		// requests still produce a single worker-side install.
		//
		// TODO(distributed-cache): if profiling shows the per-request
		// FindAndLockNodeWithModel SELECT FOR UPDATE becomes a hot path
		// under burst load, replace this branch with a per-modelID cache
		// that holds a *list* of replicas (refreshed every ~5s in
		// background) and picks per call via PickBestReplica against
		// locally-tracked in-flight counters. Same policy, no DB round-trip
		// per inference. Trade-off: cross-frontend in-flight visibility
		// becomes eventually consistent, acceptable for 1-3 frontend
		// deployments.
		modelFile := filepath.Join(ml.ModelPath, modelFileName)
		model, err := loader(modelID, modelName, modelFile)
		if err != nil {
			// %w, not %s: the router reports a still-loading model as a typed
			// error that the HTTP layer turns into 503 plus live progress, and
			// that only survives an unbroken chain.
			return nil, fmt.Errorf("failed to route model with internal loader: %w", err)
		}
		if model == nil {
			return nil, fmt.Errorf("loader didn't return a model")
		}
		// Record the latest mapping so DistributedModelStore.Range, shutdown,
		// and listing endpoints see a representative entry. The DB is the
		// source of truth for cluster-wide state; the local store is just a
		// stub for in-process callers.
		//
		// An entry with a process is a model that this frontend loaded while
		// no worker could serve it. The stub must not replace it: the process
		// would keep running with nothing left to stop it. This request uses
		// the worker, the local copy is retired, and a later request stores
		// its stub once the entry is free.
		ml.mu.Lock()
		if cur, ok := ml.store.Get(modelID); ok && cur.Process() != nil && model.Process() == nil {
			ml.mu.Unlock()
			ml.retireLocalCopy(modelID, cur)
			return model, nil
		}
		ml.store.Set(modelID, model)
		ml.mu.Unlock()
		return model, nil
	}

	// loaded reports whether m is the model this load would produce.
	loaded := func(m *Model) bool {
		return m != nil && (!local || m.Process() != nil)
	}

	// Check if we already have a loaded model
	if !local || ml.hasLocalProcess(modelID) {
		if model := ml.checkIsLoaded(modelID); loaded(model) {
			return model, nil
		}
	}

	ml.mu.Lock()
	// A concurrent leader can publish its model between the health check above
	// and this lock acquisition. It is fresh by definition, so avoid starting a
	// duplicate load without performing another network probe under ml.mu.
	if model, ok := ml.store.Get(modelID); ok && loaded(model) {
		ml.mu.Unlock()
		return model, nil
	}

	// If a recent load attempt for this model failed, short-circuit fresh load
	// triggers until the cooldown elapses. This stops a client that keeps
	// polling a broken model from spawning (and leaking) a new backend process
	// on every request. The coalesced follower-retry below passes
	// checkCooldown=false so an in-flight burst still gets its one retry.
	if checkCooldown && !isExplicitLoad(ctx) {
		if retryAfter, backendMissing, outdated := ml.cooldownRemaining(modelID); retryAfter > 0 {
			ml.mu.Unlock()
			xlog.Debug("Model load in cooldown after a recent failure", "modelID", modelID, "retryAfter", retryAfter)
			return nil, &ModelLoadCooldownError{ModelID: modelID, RetryAfter: retryAfter, BackendMissing: backendMissing, OutdatedBackend: outdated}
		}
	}

	// Check if another goroutine is already loading this model
	if flight, isLoading := ml.loading[modelID]; isLoading {
		ml.mu.Unlock()
		// Wait for the other goroutine to finish loading, or return early if
		// this caller's context is canceled without disturbing the load.
		xlog.Debug("Waiting for model to be loaded by another request", "modelID", modelID)
		select {
		case <-flight.done:
		case <-ctx.Done():
			return nil, &loadWaitCanceledError{err: ctx.Err()}
		}
		// Now check if the model is loaded
		if !local || ml.hasLocalProcess(modelID) {
			if model := ml.checkIsLoaded(modelID); loaded(model) {
				return model, nil
			}
		}
		// If still not loaded, the other goroutine failed. Retry once as part of
		// this burst, bypassing the cooldown gate (we are not a new trigger).
		retryRelease := release
		release = nil
		return ml.loadModel(ctx, modelID, modelName, modelFileName, loader, false, retryRelease, local)
	}

	// Don't spawn a new cold load for a request whose context has already ended.
	if err := ctx.Err(); err != nil {
		ml.mu.Unlock()
		return nil, &loadWaitCanceledError{err: err}
	}

	// Mark this model as loading and hand ownership of the per-model shared
	// operation lock to the background goroutine so ShutdownModel / BlockLoads
	// still wait for the load even if the initiating client disconnects.
	flight := &inFlightLoad{done: make(chan struct{})}
	ml.loading[modelID] = flight
	bgRelease := release
	release = nil
	ml.mu.Unlock()

	modelFile := filepath.Join(ml.ModelPath, modelFileName)
	xlog.Debug("Loading model in memory from file", "file", modelFile)

	go func() {
		// Cleanup order (LIFO): remove from loading map, release the per-model
		// operation lock so ShutdownModel/BlockLoads observe the finished store
		// state, and finally close flight.done to wake waiting callers.
		defer close(flight.done)
		defer bgRelease()
		defer func() {
			ml.mu.Lock()
			delete(ml.loading, modelID)
			ml.mu.Unlock()
		}()

		model, err := loader(modelID, modelName, modelFile)
		if err != nil {
			ml.recordLoadFailure(modelID, err)
			// %w keeps the cause (a missing backend) visible to errors.Is.
			flight.err = fmt.Errorf("failed to load model with internal loader: %w", err)
			return
		}

		if model == nil {
			ml.recordLoadFailure(modelID, nil)
			flight.err = fmt.Errorf("loader didn't return a model")
			return
		}

		// A local load on a distributed frontend can find the stub of a
		// worker that is gone. Drop it with its client before the model
		// takes the entry.
		if local {
			ml.evictRemoteStub(modelID)
		}

		// Add to models map and reset any prior failure cooldown for this model.
		ml.mu.Lock()
		ml.clearLoadFailure(modelID)
		ml.store.Set(modelID, model)
		ml.mu.Unlock()

		flight.model = model
	}()

	select {
	case <-flight.done:
		return flight.model, flight.err
	case <-ctx.Done():
		return nil, &loadWaitCanceledError{err: ctx.Err()}
	}
}

func (ml *ModelLoader) ShutdownModel(modelName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
	defer cancel()
	err := ml.shutdownModel(ctx, modelName, false)
	if errors.Is(err, ErrModelBusy) && forceBackendShutdown {
		xlog.Warn("Model remained busy until the graceful shutdown deadline; forcing shutdown", "model", modelName)
		return ml.ShutdownModelForce(modelName)
	}
	return err
}

// ShutdownModelForce stops a backend without waiting for an in-flight gRPC
// call to finish first. It is used by the watchdog's busy-killer, which only
// fires once a backend has been stuck on a call past the busy timeout — the
// graceful ShutdownModel intentionally waits for active calls until its
// bounded deadline. See deleteProcess.
func (ml *ModelLoader) ShutdownModelForce(modelName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), forcedShutdownTimeout)
	defer cancel()
	return ml.shutdownModel(ctx, modelName, true)
}

// ShutdownModelAtAddress ignores stale watchdog evictions after a reload.
// Address validation and teardown share the same lifecycle lock as loading.
func (ml *ModelLoader) ShutdownModelAtAddress(modelName, address string, force bool) error {
	return ml.ShutdownModelAtAddressFor(modelName, address, force, StopUnload)
}

// ShutdownModelAtAddressFor is ShutdownModelAtAddress that records why.
func (ml *ModelLoader) ShutdownModelAtAddressFor(modelName, address string, force bool, reason StopReason) error {
	ctx, cancel := context.WithTimeout(withStopReason(context.Background(), reason), gracefulShutdownTimeout)
	defer cancel()
	release, err := ml.operations.acquireContext(ctx, modelName, true)
	if err != nil {
		return fmt.Errorf("waiting to shut down model %q: %w", modelName, err)
	}
	defer release()
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()
	m, ok := store.Get(modelName)
	if !ok || m.address != address {
		return nil
	}
	if ml.isRemoteStub(m) {
		// In distributed mode this frontend's watchdog owns only the
		// backends it started. A remote replica is unloaded by the cluster
		// (router eviction, reconciler sweeps); unloading it from here
		// would stop the model on every node that holds it.
		xlog.Debug("Watchdog eviction of a remote replica: dropping the local stub only", "model", modelName, "address", address)
		ml.evictRemoteStub(modelName)
		return nil
	}
	err = ml.deleteProcess(ctx, modelName, force)
	if errors.Is(err, ErrModelBusy) && !force && forceBackendShutdown {
		forceCtx, forceCancel := context.WithTimeout(withStopReason(context.Background(), reason), forcedShutdownTimeout)
		defer forceCancel()
		return ml.deleteProcess(forceCtx, modelName, true)
	}
	return err
}

// HasModelAtAddress reports whether the loader store still holds modelName at
// address. The watchdog uses it after a failed shutdown to tell a backend that
// is still running (store entry intact, safe to track again) from one that
// deleteProcess already tore down before it returned an error, such as a failed
// remote unload or the remote half of a local+remote placement.
func (ml *ModelLoader) HasModelAtAddress(modelName, address string) bool {
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()
	m, ok := store.Get(modelName)
	return ok && m.address == address
}

// ShutdownModelContext is the cancellation-aware lifecycle primitive used by
// both graceful and forced shutdown wrappers.
func (ml *ModelLoader) ShutdownModelContext(ctx context.Context, modelName string, force bool) error {
	return ml.shutdownModel(ctx, modelName, force)
}

func (ml *ModelLoader) shutdownModel(ctx context.Context, modelName string, force bool) error {
	release, err := ml.operations.acquireContext(ctx, modelName, true)
	if err != nil {
		return fmt.Errorf("waiting to shut down model %q: %w", modelName, err)
	}
	defer release()
	return ml.deleteProcess(ctx, modelName, force)
}

// StopLocalCopy stops the process that this frontend runs for modelName, if
// it runs one. It waits for the running calls of the process, like a graceful
// shutdown. It does not unload worker replicas and does not touch the stub of
// one: on a distributed frontend those belong to the cluster. A config change
// uses it, so that the copy on this machine does not keep serving the old
// config.
func (ml *ModelLoader) StopLocalCopy(modelName string) error {
	// The usual case on a distributed frontend: nothing runs here, and the
	// change must not wait behind a load that a worker is doing.
	if !ml.hasLocalProcess(modelName) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
	defer cancel()
	release, err := ml.operations.acquireContext(ctx, modelName, true)
	if err != nil {
		return fmt.Errorf("waiting to stop the local copy of model %q: %w", modelName, err)
	}
	defer release()
	return ml.deleteLocalProcess(ctx, modelName)
}

// isRemoteStub reports whether m is the local stub of a replica that runs on
// a worker node: distributed mode, and no process of this frontend.
func (ml *ModelLoader) isRemoteStub(m *Model) bool {
	return ml.isDistributed() && m != nil && m.Process() == nil
}

// isDistributed reports whether loads are routed to worker nodes.
func (ml *ModelLoader) isDistributed() bool {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	return ml.modelRouter != nil
}

// trackAddressBackend registers a backend reached by address with the
// watchdog, so LRU and group eviction see it loaded. In distributed mode an
// address-only backend is a remote replica, which the frontend's watchdog
// leaves to the cluster.
func (ml *ModelLoader) trackAddressBackend(modelID, address string) {
	if ml.wd == nil || ml.isDistributed() {
		return
	}
	ml.wd.AddAddressModelMap(address, modelID)
}

// evictRemoteStub drops the local stub of a remote model without telling any
// worker to stop it. A model can run as several replicas, and a connection
// error says only that the replica this stub points at is unreachable. Stopping
// the model cluster-wide (ShutdownModel) would also kill the healthy replicas
// and their in-flight requests. The next request re-routes through the
// router, whose health probe removes the registry row of a replica that is
// really gone.
func (ml *ModelLoader) evictRemoteStub(modelName string) {
	ml.mu.Lock()
	store := ml.store
	wd := ml.wd
	ml.mu.Unlock()

	m, ok := store.Get(modelName)
	// An entry with a process is not a stub. The callback of an old stub can
	// fire after this frontend loaded the model itself.
	if !ok || m.Process() != nil {
		return
	}
	store.Delete(modelName)
	if wd != nil {
		wd.Untrack(m.address)
	}
}

// hasLocalProcess reports whether the store holds modelID with a process of
// this frontend. It never probes the backend.
func (ml *ModelLoader) hasLocalProcess(modelID string) bool {
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()

	m, ok := store.Get(modelID)
	return ok && m.Process() != nil
}

// retireLocalCopy stops, in the background, the process that this frontend
// started for modelID while no worker could serve it. The router calls for
// it when a worker serves the model again. It waits for the running calls of
// the process, stops only this process and leaves the worker replicas alone.
// One retirement runs per model; a copy that stays busy past the graceful
// deadline is kept, and the next routed request tries again.
func (ml *ModelLoader) retireLocalCopy(modelID string, local *Model) {
	if _, running := ml.retiring.LoadOrStore(modelID, struct{}{}); running {
		return
	}
	go func() {
		defer ml.retiring.Delete(modelID)
		ctx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
		defer cancel()
		release, err := ml.operations.acquireContext(ctx, modelID, true)
		if err != nil {
			xlog.Debug("Could not retire the local copy of a model yet", "model", modelID, "error", err)
			return
		}
		defer release()

		ml.mu.Lock()
		store := ml.store
		ml.mu.Unlock()
		if cur, ok := store.Get(modelID); !ok || cur != local {
			return
		}
		xlog.Info("A worker serves the model again, stopping the copy on this machine", "model", modelID)
		if err := ml.deleteLocalProcess(withStopReason(ctx, StopWorkerServes), modelID); err != nil {
			xlog.Warn("Could not stop the local copy of a model", "model", modelID, "error", err)
		}
	}()
}

// isResident reports whether the model store already holds an entry for
// modelID. Unlike checkIsLoaded it never probes the backend and never evicts,
// so it is safe to call on a per-request hot path: it answers "have we been
// here before?", which is exactly what the load logging needs to distinguish a
// cold load from routine traffic against a resident model.
func (ml *ModelLoader) isResident(modelID string) bool {
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()

	_, ok := store.Get(modelID)
	return ok
}

func (ml *ModelLoader) CheckIsLoaded(s string) *Model {
	release := ml.operations.acquire(s, false)
	defer release()
	return ml.checkIsLoaded(s)
}

func (ml *ModelLoader) checkIsLoaded(s string) *Model {
	ml.mu.Lock()
	store := ml.store
	wd := ml.wd
	remoteUnloader := ml.remoteUnloader
	ml.mu.Unlock()

	m, ok := store.Get(s)
	if !ok {
		return nil
	}

	// Health checks are per model. Serializing them here prevents a cold health
	// cache from generating a burst of identical probes without blocking any
	// other model's lifecycle.
	m.healthMu.Lock()
	defer m.healthMu.Unlock()

	xlog.Debug("Model already loaded in memory", "model", s)

	// Skip the gRPC health check if the model was recently verified.
	// This avoids serializing concurrent requests behind ml.mu while each
	// one does a network round-trip (especially costly in distributed mode).
	if m.IsRecentlyHealthy() {
		xlog.Debug("Model health check cached, skipping gRPC probe", "model", s)
		return m
	}

	client := m.GRPC(false, wd)

	xlog.Debug("Checking model availability", "model", s)
	cTimeout, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	alive, err := client.HealthCheck(cTimeout)
	if !alive {
		xlog.Warn("GRPC Model not responding", "error", err)
		xlog.Warn("Deleting the process in order to recreate it")
		process := m.Process()
		if process == nil {
			// Remote/distributed model — no local process to check.
			// Only evict on definitive connection errors (node is down).
			// Timeouts may mean the node is busy, so keep the model cached. So
			// does a dial that failed in the transport: it says nothing about
			// the backend.
			if transportErr := grpc.TransportFailureOf(client); transportErr != nil {
				xlog.Warn("Remote model health check failed in the transport, keeping cached", "model", s, "error", transportErr)
				return m
			}
			if isConnectionError(err) {
				xlog.Warn("Remote model unreachable (connection error), removing from cache", "model", s, "error", err)
				if remoteUnloader != nil {
					// The stub points at one replica. deleteProcess would
					// stop the model on every node and take the healthy
					// replicas down with this one.
					ml.evictRemoteStub(s)
					return nil
				}
				if delErr := ml.deleteProcess(cTimeout, s, false); delErr != nil {
					xlog.Error("error cleaning up remote model", "error", delErr, "model", s)
				}
				return nil
			}
			xlog.Warn("Remote model health check failed (possible timeout), keeping cached", "model", s, "error", err)
			return m
		}
		if !ProcessAlive(process) {
			xlog.Debug("GRPC Process is not responding", "model", s)
			// stop and delete the process, this forces to re-load the model and re-create again the service
			err := ml.deleteProcess(cTimeout, s, true)
			if err != nil {
				xlog.Error("error stopping process", "error", err, "process", s)
			}
			return nil
		}
	}

	m.MarkHealthy()
	return m
}
