package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/diagnostics"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	processManager "github.com/mudler/go-processmanager"
	"github.com/mudler/xlog"
	"github.com/phayes/freeport"
	"google.golang.org/protobuf/proto"
)

const (
	LLamaCPP   = "llama-cpp"
	IKLLamaCPP = "ik-llama-cpp"
)

var Aliases = map[string]string{
	"go-llama":               LLamaCPP,
	"llama":                  LLamaCPP,
	OhMyLlamaCPP:             LLamaCPP,
	ohMyLlamaCPP:             LLamaCPP,
	"ik_llama":               IKLLamaCPP,
	"ik-llama":               IKLLamaCPP,
	"embedded-store":         LocalStoreBackend,
	"valkey":                 ValkeyStoreBackend,
	"qdrant":                 QdrantStoreBackend,
	"huggingface-embeddings": TransformersBackend,
	"transformers-musicgen":  TransformersBackend,
	"sentencetransformers":   TransformersBackend,
	"mamba":                  TransformersBackend,
	"stablediffusion":        StableDiffusionGGMLBackend,
}

func CanonicalBackend(name string) string {
	b := strings.ToLower(ResolveModelBackend(name))
	if real, ok := Aliases[b]; ok {
		return real
	}
	return b
}

var TypeAlias = map[string]string{
	"sentencetransformers":   "SentenceTransformer",
	"huggingface-embeddings": "SentenceTransformer",
	"mamba":                  "Mamba",
	"transformers-musicgen":  "MusicgenForConditionalGeneration",
}

const (
	WhisperBackend             = "whisper"
	StableDiffusionGGMLBackend = "stablediffusion-ggml"
	Trellis2CppBackend         = "trellis2cpp"

	TransformersBackend = "transformers"
	LocalStoreBackend   = "local-store"
	ValkeyStoreBackend  = "valkey-store"
	QdrantStoreBackend  = "qdrant-store"

	// Proxy backends serve a model by forwarding to another server instead
	// of loading weights. Core special-cases both (credentials, failover
	// kind, PII defaults), so every check goes through these names.
	CloudProxyBackend   = "cloud-proxy"
	LocalAIProxyBackend = "localai-proxy"
)

// starts the grpcModelProcess for the backend, and returns a grpc client
// It also loads the model
func (ml *ModelLoader) grpcModel(backend string, o *Options) func(string, string, string) (*Model, error) {
	return func(modelID, modelName, modelFile string) (*Model, error) {
		xlog.Debug("Loading Model with gRPC", "modelID", modelID, "file", modelFile, "backend", backend)

		// Distributed mode: delegate to the model router if set. No load
		// event is emitted here: this branch runs per inference request and
		// the actual load happens on the worker node. The options finalizer
		// does not run here either: the router completes the options itself
		// when it sends a load, so a request for a loaded model costs nothing
		// extra and the options it stores hold no secret.
		ml.mu.Lock()
		router := ml.modelRouter
		ml.mu.Unlock()
		// A load marked local skips the router: Load already asked it, and it
		// answered that no worker can serve the model (ErrFallbackLocal).
		if router != nil && !o.localPlacement {
			xlog.Info("Routing model to remote node via ModelRouter", "modelID", modelID, "backend", backend)
			// This measures the callback, not transport or worker execution.
			end := diagnostics.Begin(o.context, diagnostics.PhaseModelRouterCallback)
			model, err := router(o.context, backend, modelID, modelName, modelFile, o.configRevision, o.gRPCOptions, o.parallelRequests)
			outcome := diagnostics.OutcomeOK
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				outcome = diagnostics.OutcomeCanceled
			} else if err != nil {
				outcome = diagnostics.OutcomeError
			}
			end(outcome, 0)
			return model, err
		}

		// Local cold loads outlive the initiating request so a client
		// disconnecting mid-load does not cancel option finalization or the
		// backend LoadModel RPC, kill the backend process, or arm the failure
		// cooldown.
		start := time.Now()
		loadOpts, err := o.withoutCancel().finalized()
		if err != nil {
			// Nothing started, but the model still did not load.
			ml.notifyLoadObserver(BackendLoadEvent{ModelID: modelID, ModelName: modelName, Backend: backend, Duration: time.Since(start), Err: err})
			return nil, err
		}
		uri := ml.GetAllExternalBackends(loadOpts)[backend]
		started := BackendLoadEvent{ModelID: modelID, ModelName: modelName, Backend: backend, BackendURI: uri}
		finish, admissionErr := ml.notifyLoadStarted(started)
		if admissionErr != nil {
			return nil, admissionErr
		}
		m, err := ml.spawnGRPCModel(backend, uri, loadOpts, modelID, modelName, modelFile)
		completed := BackendLoadEvent{
			ModelID:    modelID,
			ModelName:  modelName,
			Backend:    backend,
			BackendURI: uri,
			Duration:   time.Since(start),
			Err:        err,
		}
		ml.notifyLoadObserver(completed)
		if finish != nil {
			finish(completed)
		}
		return m, err
	}
}

// spawnGRPCModel starts the backend process (or attaches to a remote
// address), waits for it to come up, and issues the LoadModel RPC. Reached
// only for actual loads: LoadModel resolves cache hits and coalesces
// concurrent loads before invoking the grpcModel closure. uri is the
// resolved external-backend runtime (empty when the backend isn't
// registered).
func (ml *ModelLoader) spawnGRPCModel(backend, uri string, o *Options, modelID, modelName, modelFile string) (_ *Model, err error) {
	defer func() { err = withInstalledVersionHint(backend, uri, err) }()

	var client *Model

	getFreeAddress := func() (string, error) {
		port, err := freeport.GetFreePort()
		if err != nil {
			return "", fmt.Errorf("failed allocating free ports: %s", err.Error())
		}
		return fmt.Sprintf("127.0.0.1:%d", port), nil
	}

	// If no specific model path is set for transformers/HF, set it to the model path
	for _, env := range []string{"HF_HOME", "TRANSFORMERS_CACHE", "HUGGINGFACE_HUB_CACHE"} {
		if os.Getenv(env) == "" {
			err := os.Setenv(env, ml.ModelPath)
			if err != nil {
				xlog.Error("unable to set environment variable to modelPath", "error", err, "name", env, "modelPath", ml.ModelPath)
			}
		}
	}

	// Check if the backend is provided as external
	if uri != "" {
		xlog.Debug("Loading external backend", "uri", uri)
		// check if uri is a file or an address
		if fi, err := os.Stat(uri); err == nil {
			xlog.Debug("external backend is file", "file", fi)
			serverAddress, err := getFreeAddress()
			if err != nil {
				return nil, fmt.Errorf("failed allocating free ports: %s", err.Error())
			}
			// Make sure the process is executable
			process, err := ml.StartProcess(uri, modelID, serverAddress, o.envVars)
			if err != nil {
				xlog.Error("failed to launch", "error", err, "path", uri)
				return nil, err
			}

			xlog.Debug("GRPC Service Started")

			client = NewModel(modelID, serverAddress, process)
			client.guard = ml.hideOutputOf(modelID)
		} else {
			xlog.Debug("external backend is a uri")
			// address
			client = NewModel(modelID, uri, nil)
		}
	} else {
		xlog.Error("Backend not found", "backend", backend)
		return nil, fmt.Errorf("%w: %s", ErrBackendNotFound, backend)
	}

	xlog.Debug("Wait for the service to start up")

	// Wait for the service to start up
	ready := false
	for i := range o.grpcAttempts {
		alive, err := client.GRPC(o.parallelRequests, ml.wd).HealthCheck(context.Background())
		if alive {
			xlog.Debug("GRPC Service Ready")
			ready = true
			break
		}
		if err != nil && i == o.grpcAttempts-1 {
			xlog.Error("failed starting/connecting to the gRPC service", "error", err)
		}
		time.Sleep(time.Duration(o.grpcAttemptsDelay) * time.Second)
	}

	if !ready {
		xlog.Debug("GRPC Service NOT ready")
		startupErr := ml.grpcStartupError(client.Process(), modelID)
		ml.stopLoadProcess(client, modelID)
		return nil, startupErr
	}

	// Clone before setting the per-load fields: o.gRPCOptions is shared by
	// retried/auto-discovery attempts, and a plain struct copy would copy
	// the protobuf message's internal mutex.
	options := proto.Clone(o.gRPCOptions).(*pb.ModelOptions)
	options.Model = modelName
	options.ModelFile = modelFile
	options.ModelPath = ml.ModelPath

	xlog.Debug("GRPC: Loading model", "modelID", modelID, "backend", backend)

	res, err := client.GRPC(o.parallelRequests, ml.wd).LoadModel(detachedLoadContext(o.context), options)
	if err != nil {
		stderrTail := ml.stopLoadProcess(client, modelID)
		return nil, outdatedBackend(backend, withBackendStderr(fmt.Errorf("could not load model: %w", err), stderrTail))
	}
	if !res.Success {
		stderrTail := ml.stopLoadProcess(client, modelID)
		return nil, outdatedBackend(backend, withBackendStderr(fmt.Errorf("could not load model (no success): %s", res.Message), stderrTail))
	}
	client.SetMemoryFit(MemoryFitFromLoadMetadata(res.Metadata))
	client.SetEngineDefaults(EngineDefaultsFromLoadMetadata(res.Metadata))

	// Register size for size-aware eviction using the caller-supplied estimate
	// (computed via pkg/vram, which handles multi-file and non-GGUF models).
	if ml.wd != nil && o.modelSize != nil {
		if size := o.modelSize(); size > 0 {
			ml.wd.RegisterModelSize(modelID, size)
		}
	}

	// StartProcess registers a spawned backend with the watchdog. A backend
	// reached by address has no process, so register it here or LRU and group
	// eviction never see it loaded.
	if client.Process() == nil {
		ml.trackAddressBackend(modelID, uri)
	}

	return client, nil
}

const (
	startupStderrTailBytes = 4096
	loadStderrTailLines    = 10
)

func (ml *ModelLoader) grpcStartupError(process *processManager.Process, modelID string) error {
	if process == nil {
		return errors.New("grpc service not ready")
	}

	select {
	case <-process.Done():
	default:
		return withBackendStderr(errors.New("grpc service not ready"), ml.stderrTail(process, modelID, loadStderrTailLines))
	}

	exitCode, err := process.ExitCode()
	if err != nil {
		return errors.New("grpc service not ready: backend process exited before becoming ready")
	}

	diagnostic := ml.stderrTail(process, modelID, loadStderrTailLines)
	if diagnostic == "" {
		return fmt.Errorf("grpc service not ready: backend process exited with code %s", strings.TrimSpace(exitCode))
	}
	return fmt.Errorf("grpc service not ready: backend process exited with code %s: %s", strings.TrimSpace(exitCode), diagnostic)
}

func (ml *ModelLoader) stderrTail(process *processManager.Process, modelID string, maxLines int) string {
	if process == nil {
		return ""
	}
	if ml != nil && ml.outputHidden(modelID) {
		return ""
	}
	return readStderrTail(process.StderrPath(), startupStderrTailBytes, maxLines)
}

// withBackendStderr attaches a backend's captured stderr tail to a failed load
// error when non-empty and not already present in the error text. Wrapping
// with %w preserves errors.Is/errors.As chains.
func withBackendStderr(err error, stderrTail string) error {
	if err == nil {
		return nil
	}
	stderrTail = strings.TrimSpace(stderrTail)
	if stderrTail == "" || strings.Contains(err.Error(), stderrTail) {
		return err
	}
	return fmt.Errorf("%w. Last stderr:\n%s", err, stderrTail)
}

func lastNonEmptyLine(path string, maxBytes int64) string {
	return readStderrTail(path, maxBytes, 1)
}

func readStderrTail(path string, maxBytes int64, maxLines int) string {
	if path == "" || maxBytes <= 0 || maxLines <= 0 {
		return ""
	}
	// #nosec G304 -- path comes from the process manager for this backend's stderr file.
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(info.Size()-maxBytes, 0)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	contents, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	text := string(contents)
	if start > 0 {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	rawLines := strings.Split(text, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

// stopLoadProcess tears down a backend process whose load did not complete and
// returns the redacted tail of its stderr captured before sending the stop
// signal and before cleaning up the process runtime directory.
// The stop error is only logged: the load error is what the caller reports.
func (ml *ModelLoader) stopLoadProcess(client *Model, modelID string) string {
	process := client.Process()
	if process == nil {
		return ""
	}
	ml.noteFailedLoad(process)
	stderrTail := ml.stderrTail(process, modelID, loadStderrTailLines)
	if err := process.Stop(); err != nil {
		xlog.Warn("failed to stop backend process after failed load", "error", err, "modelID", modelID)
	}
	ml.cleanupProcessRuntime(process)
	return stderrTail
}

// parallelSlotsFromOptions returns the effective n_parallel from the backend
// option strings ("parallel:N" / "n_parallel:N"), or "1" when unset — the
// llama.cpp default. Used only for the effective-tuning load log.
func parallelSlotsFromOptions(opts []string) string {
	for _, o := range opts {
		k, v, ok := strings.Cut(o, ":")
		if ok && (k == "parallel" || k == "n_parallel") {
			return strings.TrimSpace(v)
		}
	}
	return "1"
}

func (ml *ModelLoader) backendLoader(opts ...Option) (client grpc.Backend, err error) {
	o := NewOptions(opts...)

	// backendLoader is not a synonym for "a model is being loaded": in
	// distributed mode Load() deliberately bypasses the local cache and calls
	// it on every inference request so SmartRouter re-picks a replica per
	// request. Announcing a load unconditionally therefore made ordinary
	// traffic against a resident model look like a retry storm in the INFO
	// log. Reserve INFO for a genuine cold load; keep the per-call trace at
	// DEBUG for anyone actually following the routing path.
	coldLoad := !ml.isResident(o.modelID)

	if coldLoad {
		xlog.Info("BackendLoader starting", "modelID", o.modelID, "backend", o.backendString, "model", o.model)
	} else {
		xlog.Debug("BackendLoader invoked for an already-resident model", "modelID", o.modelID, "backend", o.backendString, "model", o.model)
	}

	// Surface the effective performance-relevant runtime options at load (some of
	// these are auto-tuned for the detected hardware). Logged once per load so an
	// admin can see what will actually run and pin or override any value in the
	// model YAML — or set LOCALAI_DISABLE_HARDWARE_DEFAULTS=true to turn the
	// hardware auto-tuning off entirely. Gated on an LLM-ish load (context set) so
	// TTS/audio/other backends stay quiet, and on a cold load so it stays "once
	// per load" rather than once per request.
	if opt := o.gRPCOptions; coldLoad && opt != nil && opt.ContextSize > 0 {
		xlog.Info("effective runtime tuning (override in the model YAML; LOCALAI_DISABLE_HARDWARE_DEFAULTS=true disables hardware auto-tuning)",
			"modelID", o.modelID,
			"context", opt.ContextSize,
			"n_batch", opt.NBatch,
			"n_gpu_layers", opt.NGPULayers,
			"parallel", parallelSlotsFromOptions(opt.Options),
			"flash_attention", opt.FlashAttention,
			"f16", opt.F16Memory)
	}

	backend := CanonicalBackend(o.backendString)
	if typeAlias, ok := TypeAlias[strings.ToLower(o.backendString)]; ok {
		o.gRPCOptions.Type = typeAlias
	}

	modelFileName := o.modelFile
	if modelFileName == "" {
		modelFileName = o.model
	}
	model, err := ml.loadModelWithFileContext(o.context, o.modelID, o.model, modelFileName, ml.grpcModel(backend, o), o.localPlacement)
	if err != nil {
		var waitCanceled *loadWaitCanceledError
		if errors.As(err, &waitCanceled) {
			// The caller stopped waiting because its own context ended; the
			// detached cold load continues in the background (or never started
			// if ctx was already canceled). Never tear down the model or log
			// this as a backend load failure.
			xlog.Debug("Client canceled while waiting for model load", "modelID", o.modelID, "error", waitCanceled.err, "backend", o.backendString)
			return nil, waitCanceled.err
		}
		// Defensive cleanup applies only to local cold loads. In distributed
		// mode Load() calls backendLoader on every request and SmartRouter
		// owns failed-load cleanup on workers; calling StopGRPC here runs
		// ShutdownModel -> UnloadRemoteModelContext and stops healthy replicas
		// across all nodes (both when a local stub is present and when
		// DistributedModelStore.Range reports cluster-resident replicas on a
		// cold frontend). For an already-resident local model, a refused load
		// must not tear down the running entry.
		if coldLoad {
			ml.mu.Lock()
			distributed := ml.modelRouter != nil
			ml.mu.Unlock()
			if !distributed {
				if stopErr := ml.StopGRPC(only(o.modelID)); stopErr != nil {
					xlog.Debug("cleanup stop after failed load", "error", stopErr, "model", o.modelID)
				}
			}
		}
		// A model held by a failed distributed load, or still loading, is an
		// answer to retry later, not a fault of this request.
		var retry interface{ RetryLater() bool }
		if errors.As(err, &retry) && retry.RetryLater() {
			xlog.Info("Model is not available yet", "modelID", o.modelID, "reason", err)
		} else {
			xlog.Error("Failed to load model", "modelID", o.modelID, "error", err, "backend", o.backendString)
		}
		return nil, err
	}

	return model.GRPC(o.parallelRequests, ml.wd), nil
}

// retryEnforce repeatedly invokes fn until it returns NeedMore=false or the
// retry budget is exhausted. It sleeps `retryInterval` between attempts and
// logs progress under `label`. Used by both LRU and group-exclusivity
// enforcement so the busy-model wait behaviour is identical.
func retryEnforce(fn func() EnforceLRULimitResult, maxRetries int, retryInterval time.Duration, label string) {
	for attempt := range maxRetries {
		result := fn()
		if !result.NeedMore {
			if result.EvictedCount > 0 {
				xlog.Info("[ModelLoader] "+label+" enforcement complete", "evicted", result.EvictedCount)
			}
			return
		}
		if attempt < maxRetries-1 {
			xlog.Info("[ModelLoader] Waiting for busy models to become idle before eviction",
				"label", label,
				"evicted", result.EvictedCount,
				"attempt", attempt+1,
				"maxRetries", maxRetries,
				"retryIn", retryInterval)
			time.Sleep(retryInterval)
		} else {
			xlog.Warn("[ModelLoader] "+label+" enforcement incomplete after max retries",
				"evicted", result.EvictedCount,
				"reason", "conflicts are still busy or pinned")
		}
	}
}

// enforceLRULimit enforces the LRU limit before loading a new model.
// This is called before loading a model to ensure we don't exceed the limit.
// It accounts for models that are currently being loaded by other goroutines.
// If models are busy and can't be evicted, it will wait and retry until space is available.
func (ml *ModelLoader) enforceLRULimit() {
	if ml.wd == nil {
		return
	}

	pendingLoads := ml.GetLoadingCount()

	ml.mu.Lock()
	maxRetries := ml.lruEvictionMaxRetries
	retryInterval := ml.lruEvictionRetryInterval
	ml.mu.Unlock()

	retryEnforce(func() EnforceLRULimitResult {
		return ml.wd.EnforceLRULimit(pendingLoads)
	}, maxRetries, retryInterval, "LRU")
}

// enforceGroupExclusivity evicts every loaded model that shares a concurrency
// group with modelID before loading proceeds. Reuses the LRU retry settings so
// busy conflicts wait for the same window as a busy LRU eviction.
func (ml *ModelLoader) enforceGroupExclusivity(modelID string) {
	if ml.wd == nil {
		return
	}

	ml.mu.Lock()
	maxRetries := ml.lruEvictionMaxRetries
	retryInterval := ml.lruEvictionRetryInterval
	ml.mu.Unlock()

	retryEnforce(func() EnforceLRULimitResult {
		return ml.wd.EnforceGroupExclusivity(modelID)
	}, maxRetries, retryInterval, "group-exclusivity")
}

// waitForRoom is the load gate with model swap off. It never unloads a
// model: it waits up to the LRU retry window for room to free up (an idle
// unload, a stop) and then refuses with a retryable error, so the request
// does not load over the limit.
func (ml *ModelLoader) waitForRoom(modelID string) error {
	if ml.wd == nil {
		return nil
	}
	ml.mu.Lock()
	maxRetries := ml.lruEvictionMaxRetries
	retryInterval := ml.lruEvictionRetryInterval
	ml.mu.Unlock()

	for attempt := 0; ; attempt++ {
		if !ml.wd.NeedsRoom(modelID, ml.GetLoadingCount()) {
			return nil
		}
		if attempt >= maxRetries-1 {
			break
		}
		time.Sleep(retryInterval)
	}
	retryAfter := retryInterval * time.Duration(max(maxRetries, 1))
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	xlog.Info("[ModelLoader] Model swap is off and no room is free; refusing the load", "model", modelID)
	return &ModelSwapDisabledError{ModelID: modelID, RetryAfter: retryAfter}
}

// updateModelLastUsed updates the last used time for a model (for LRU tracking)
func (ml *ModelLoader) updateModelLastUsed(m *Model) {
	if ml.wd == nil || m == nil {
		return
	}
	ml.wd.UpdateLastUsed(m.address)
}

// backendRunsHere reports whether this machine can start the backend that o
// names: it is installed as a file. A backend with no name, or one that is
// only an address, never counts. A distributed frontend installs backends on
// its workers, so most frontends have none.
func (ml *ModelLoader) backendRunsHere(o *Options) bool {
	if o.backendString == "" {
		return false
	}
	uri := ml.GetAllExternalBackends(o)[CanonicalBackend(o.backendString)]
	if uri == "" {
		return false
	}
	fi, err := os.Stat(uri)
	return err == nil && !fi.IsDir()
}

// checkLoaded is CheckIsLoaded for Load. For a local load on a distributed
// frontend only a model with a process of this frontend counts: the stub of
// a worker replica is not a model that this machine serves.
func (ml *ModelLoader) checkLoaded(modelID string, local bool) *Model {
	if local && !ml.hasLocalProcess(modelID) {
		return nil
	}
	m := ml.CheckIsLoaded(modelID)
	if local && (m == nil || m.Process() == nil) {
		return nil
	}
	return m
}

func (ml *ModelLoader) Load(opts ...Option) (grpc.Backend, error) {
	o := NewOptions(opts...)
	diagnostics.Mark(o.context, diagnostics.PhaseModelInit)

	// Every request reaches its model through Load, local or distributed,
	// cached or cold, so this is the one place that sees all uses.
	ml.touchModelUsage(o.modelID)

	ml.mu.Lock()
	distributed := ml.modelRouter != nil
	ml.mu.Unlock()

	// In distributed mode, SmartRouter must run per inference request so
	// PickBestReplica (core/services/nodes/replicapicker.go) picks the
	// least-loaded replica each time. Bypass the local cache and the local
	// LRU / concurrency-group watchdog enforcement: both are scoped to the
	// in-process Model store, which in distributed mode only holds stubs for
	// remote replicas. SmartRouter handles cluster-wide eviction
	// (evictLRUAndFreeNode) and concurrency-group anti-affinity
	// (narrowByGroupAntiAffinity) at the scheduler layer.
	//
	// TODO(distributed-cache): see LoadModel for the rotating-replica-cache
	// integration point that would let hot paths skip the per-request DB
	// round-trip without giving up the shared PickBestReplica policy.
	// local is true for a load that the router sent back to this machine.
	local := false
	if distributed {
		client, err := ml.backendLoader(opts...)
		if err == nil {
			if m := ml.CheckIsLoaded(o.modelID); m != nil && m.Process() == nil {
				client = newConnectionEvictingClient(client, o.modelID, func() {
					ml.evictRemoteStub(o.modelID)
				})
			}
			return client, nil
		}
		// The router decides alone whether this machine may serve the model
		// (ErrFallbackLocal). A frontend that has no runnable backend for it
		// returns the router error as is, so the client still gets the answer
		// of the cluster (503 and Retry-After) and not "backend not found".
		if !errors.Is(err, ErrFallbackLocal) || !ml.backendRunsHere(o) {
			return nil, err
		}
		// From here the load is a single-node load: the limits, the group
		// exclusivity, the wait for room, the failure cooldown and the
		// per-model coalescing below all apply to it.
		xlog.Info("No worker can serve the model, loading it on this machine", "modelID", o.modelID)
		opts = append(opts, withLocalPlacement())
		local = true
	}

	// Return earlier if we have a model already loaded
	// (avoid looping through all the backends)
	if m := ml.checkLoaded(o.modelID, local); m != nil {
		xlog.Debug("Model already loaded", "model", o.modelID)
		// Update last used time for LRU tracking
		ml.updateModelLastUsed(m)
		client := m.GRPC(o.parallelRequests, ml.wd)
		// Wrap remote models so connection errors during inference trigger eviction
		if m.Process() == nil {
			client = newConnectionEvictingClient(client, o.modelID, func() {
				if err := ml.ShutdownModel(o.modelID); err != nil {
					xlog.Debug("evicting a model after its connection failed", "model", o.modelID, "error", err)
				}
			})
		}
		return client, nil
	}

	// Avoid evicting healthy resident models or starting a cold load when the
	// caller's request context has already ended.
	if o.context != nil && o.context.Err() != nil {
		return nil, o.context.Err()
	}

	// Evict any loaded model that shares a concurrency group with the
	// requested one before applying the global LRU cap — group eviction may
	// already make room, and otherwise LRU might evict an unrelated model
	// only for the group check to immediately evict another.
	if ml.ModelSwapEnabled() {
		ml.enforceGroupExclusivity(o.modelID)

		// Enforce LRU limit before loading a new model
		ml.enforceLRULimit()
	} else if err := ml.waitForRoom(o.modelID); err != nil {
		return nil, err
	}

	// if a backend is defined, return the loader directly
	if o.backendString != "" {
		client, err := ml.backendLoader(opts...)
		if err != nil {
			return nil, err
		}
		// Wrap remote models so connection errors during inference trigger eviction
		if m := ml.CheckIsLoaded(o.modelID); m != nil && m.Process() == nil {
			client = newConnectionEvictingClient(client, o.modelID, func() {
				if err := ml.ShutdownModel(o.modelID); err != nil {
					xlog.Debug("evicting a model after its connection failed", "model", o.modelID, "error", err)
				}
			})
		}
		return client, nil
	}

	// Otherwise scan for backends in the asset directory
	var err error

	// Collect the installed/external backends (the map is unordered).
	available := []string{}
	for b := range ml.GetAllExternalBackends(o) {
		available = append(available, b)
	}

	// Build a deterministic, file-type-filtered candidate list so an
	// incompatible backend (e.g. an audio codec like opus) can never win the
	// trial loop for a GGUF/LLM model. See SelectAutoLoadBackends / #9287.
	autoLoadBackends := SelectAutoLoadBackends(available, o.model)

	if len(autoLoadBackends) == 0 {
		xlog.Error("No backends found")
		return nil, fmt.Errorf("no backends found")
	}

	xlog.Debug("Loading from the following backends (in order)", "backends", autoLoadBackends)

	xlog.Info("Trying to load the model", "modelID", o.modelID, "backends", autoLoadBackends)

	for _, key := range autoLoadBackends {
		xlog.Info("Attempting to load", "backend", key)
		options := append(opts, []Option{
			WithBackendString(key),
		}...)

		model, modelerr := ml.backendLoader(options...)
		if modelerr == nil && model != nil {
			xlog.Info("Loads OK", "backend", key)
			// Wrap remote models so connection errors during inference trigger eviction
			if m := ml.CheckIsLoaded(o.modelID); m != nil && m.Process() == nil {
				model = newConnectionEvictingClient(model, o.modelID, func() {
					if err := ml.ShutdownModel(o.modelID); err != nil {
						xlog.Debug("evicting a model after its connection failed", "model", o.modelID, "error", err)
					}
				})
			}
			return model, nil
		} else if modelerr != nil {
			if o.context != nil && o.context.Err() != nil && errors.Is(modelerr, o.context.Err()) {
				return nil, modelerr
			}
			err = errors.Join(err, fmt.Errorf("[%s]: %w", key, modelerr))
			xlog.Info("Fails", "backend", key, "error", modelerr.Error())
		} else if model == nil {
			err = errors.Join(err, fmt.Errorf("backend %s returned no usable model", key))
			xlog.Info("Fails", "backend", key, "error", "backend returned no usable model")
		}
	}

	return nil, fmt.Errorf("could not load model - all backends returned error: %s", err.Error())
}
