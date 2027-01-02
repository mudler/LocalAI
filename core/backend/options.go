package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/priority"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/trace"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	"github.com/mudler/LocalAI/pkg/downloader"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/xlog"
)

// ModelLoadTraceObserver returns the ModelLoader load observer that records
// a model_load backend trace for every successful real load (backend process
// spawn + LoadModel RPC; cache hits never reach the observer). Failures are
// deliberately skipped here: the modality wrappers already record them via
// recordModelLoadFailure with request context, and the backend auto-discovery
// scan probes several backends before one succeeds — tracing every probe
// failure would bury the buffer in noise.
//
// The traced data includes the resolved backend runtime (the installed
// backend's launcher path, which names the variant directory) — that is what
// identifies WHICH build served the load. A stale installed backend is
// invisible in the model config but obvious here.
func ModelLoadTraceObserver(appConfig *config.ApplicationConfig) func(model.BackendLoadEvent) (func(model.BackendLoadEvent), error) {
	return func(ev model.BackendLoadEvent) (func(model.BackendLoadEvent), error) {
		release, err := AcquireGlobalBackendSlot()
		if err != nil {
			return nil, err
		}
		if !appConfig.EnableTracing {
			return func(model.BackendLoadEvent) { release() }, nil
		}
		trace.InitBackendTracingIfEnabled(appConfig.TracingMaxItems, appConfig.TracingMaxBodyBytes)
		started := time.Now()
		id := trace.BeginBackendTrace(trace.BackendTrace{Timestamp: started, Type: trace.BackendTraceModelLoad, ModelName: ev.ModelID, Backend: ev.Backend, Summary: "Loading model"})
		return func(done model.BackendLoadEvent) {
			defer release()
			if done.Err != nil {
				trace.CancelBackendTrace(id)
				return
			}
			trace.RecordBackendTrace(trace.BackendTrace{
				ID:        id,
				Timestamp: started,
				Duration:  done.Duration,
				Type:      trace.BackendTraceModelLoad,
				ModelName: done.ModelID,
				Backend:   done.Backend,
				Summary:   "Model loaded",
				Data: map[string]any{
					"model_file":      done.ModelName,
					"backend_runtime": done.BackendURI,
				},
			})
		}, nil
	}
}

// PreloadModel warms a model into memory without running any inference, so the
// first real request doesn't pay the backend's cold-start load cost. It uses
// the same ModelOptions + ml.Load path the modality functions use, so a
// subsequent inference call hits the loader cache instead of reloading. Load
// failures are recorded and returned; callers that warm models opportunistically
// (e.g. realtime session warm-up) typically log and continue, since the lazy
// path will retry on first use.
func PreloadModel(ctx context.Context, ml *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig) error {
	opts := ModelOptions(modelConfig, appConfig, model.WithContext(ctx))
	if _, err := ml.Load(opts...); err != nil {
		recordModelLoadFailure(appConfig, modelConfig.Name, modelConfig.Backend, err, nil)
		return err
	}
	return nil
}

// recordModelLoadFailure records a backend trace when model loading fails.
func recordModelLoadFailure(appConfig *config.ApplicationConfig, modelName, backend string, err error, data map[string]any) {
	if !appConfig.EnableTracing {
		return
	}
	trace.InitBackendTracingIfEnabled(appConfig.TracingMaxItems, appConfig.TracingMaxBodyBytes)
	trace.RecordBackendTrace(trace.BackendTrace{
		Timestamp: time.Now(),
		Type:      trace.BackendTraceModelLoad,
		ModelName: modelName,
		Backend:   backend,
		Summary:   "Model load failed",
		Error:     err.Error(),
		Data:      data,
	})
}

// estimateModelSizeBytes uses the unified EstimateModel entry point to compute
// the total weight-file size for a model config.  It collects all weight files
// from DownloadFiles, Model, and MMProj, and also extracts the HuggingFace
// repo ID so EstimateModel can fall back to the HF API when local file
// metadata is unavailable (e.g. not-yet-downloaded models).
func estimateModelSizeBytes(c config.ModelConfig, modelsPath string) int64 {
	seen := make(map[string]bool)
	input := vram.ModelEstimateInput{}
	managedPrimary := len(c.Artifacts) > 0 && c.Artifacts[0].Resolved != nil

	addFile := func(uri string, size int64) {
		if !vram.IsWeightFile(uri) {
			return
		}
		resolved := uri
		if !strings.Contains(uri, "://") {
			resolved = "file://" + filepath.Join(modelsPath, uri)
		}
		if seen[resolved] {
			return
		}
		seen[resolved] = true
		input.Files = append(input.Files, vram.FileInput{URI: resolved, Size: size})
	}

	// tryHFRepo resolves any huggingface:// or hf:// URI to an HTTPS URL and
	// then extracts the org/model repo ID for use as the HF fallback path.
	tryHFRepo := func(uri string) {
		if input.HFRepo != "" {
			return
		}
		resolved := downloader.URI(uri).ResolveURL()
		if repoID, ok := vram.ExtractHFRepoID(resolved); ok {
			input.HFRepo = repoID
		}
	}

	for _, f := range c.DownloadFiles {
		uriStr := string(f.URI)
		addFile(uriStr, 0)
		if !managedPrimary {
			tryHFRepo(uriStr)
		}
	}
	if managedPrimary {
		// The snapshot directory is derived from the cache key, not from
		// ModelFileName(): for a single-file artifact ModelFileName() resolves to
		// the file inside the snapshot, whereas the manifest and every artifact
		// file live relative to the snapshot directory itself.
		if snapshotDir, err := modelartifacts.RelativeSnapshotPath(c.Artifacts[0].Resolved.CacheKey); err == nil {
			manifest, err := modelartifacts.ReadManifest(filepath.Join(modelsPath, filepath.Dir(snapshotDir), "manifest.json"))
			if err == nil {
				for _, file := range manifest.Files {
					addFile(filepath.Join(snapshotDir, filepath.FromSlash(file.Path)), file.Size)
				}
			}
		}
	} else {
		addFile(c.Model, 0)
		tryHFRepo(c.Model)
	}
	if c.MMProj != "" {
		addFile(c.MMProj, 0)
	}

	if len(input.Files) == 0 && input.HFRepo == "" {
		return 0
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := vram.EstimateModelMultiContext(ctx, input, nil)
	if err != nil || result.SizeBytes == 0 {
		return 0
	}
	return int64(result.SizeBytes)
}

// effectiveThreads resolves the thread count a backend is asked to use.
// Per-model threads wins: SetDefaults already fills an unset per-model value
// from the app-level --threads, so overriding a set value with the app value
// here would make the YAML `threads:` knob dead config (it did, for years —
// e.g. a tiny VAD model could never opt down from the global pool size).
func effectiveThreads(c config.ModelConfig, appThreads int) int {
	if c.Threads != nil && *c.Threads > 0 {
		return *c.Threads
	}
	if appThreads > 0 {
		return appThreads
	}
	return 1
}

func ModelOptions(c config.ModelConfig, so *config.ApplicationConfig, opts ...model.Option) []model.Option {
	defOpts := []model.Option{
		model.WithBackendString(c.Backend),
		model.WithModel(c.Model),
		model.WithContext(so.Context),
		model.WithModelID(c.ModelID()),
	}
	// Use the revision stamped when the configuration was parsed, and only
	// that. By this point c has been merged with the request's prediction
	// parameters and had SetDefaults applied, so hashing it here would produce
	// a revision that depends on the request body and on whether the model file
	// parsed, which the controller reads as a config change and rejects. Every
	// config the loader hands out is stamped; an unstamped one was synthesized
	// elsewhere and is routed without a revision rather than with a wrong one.
	if revision := c.PersistedConfigRevision(); revision != "" {
		defOpts = append(defOpts, model.WithConfigRevision(revision))
	} else {
		xlog.Warn("Model configuration carries no revision stamp; routing without one",
			"model", c.ModelID())
	}
	managedPrimary := len(c.Artifacts) > 0 && c.Artifacts[0].Resolved != nil
	if managedPrimary {
		defOpts = append(defOpts, model.WithModelFile(c.ModelFileName()))
	}

	threads := effectiveThreads(c, so.Threads)
	c.Threads = &threads

	grpcOpts := grpcModelOpts(c, so.SystemState.Model.ModelsPath)
	// A thread count that nobody set is this host's default. In distributed
	// mode the node that runs the model replaces it with its own.
	grpcOpts.ThreadsManaged = c.ThreadsAreDefault() && so.ThreadsAutoDetected
	// The disk prompt cache settings are global and change at runtime: they
	// reach the backend at load, and an option of the model wins.
	pcCfg := so.PromptCache
	if pcCfg.UserQuotaMiB == 0 && so.PromptCacheAutoQuota != nil {
		if q := so.PromptCacheAutoQuota(); q > 0 {
			pcCfg.UserQuotaMiB = int(max(q>>20, 1))
		}
	}
	grpcOpts.Options = config.WithPromptCacheDiskOptions(grpcOpts.Options, c.Backend, pcCfg)
	defOpts = append(defOpts, model.WithLoadGRPCLoadModelOpts(grpcOpts))
	if c.IsRemoteProxy() && c.Proxy.Remote != "" {
		// The model loader runs this finalizer only for a load in this
		// process, never on a cache hit. In distributed mode the loader hands
		// the options to the router without it: the router resolves the key
		// with LoadOptionsFinalizer when it sends a load to a worker, so a
		// request for a loaded model costs no key lookup and the options that
		// the node registry stores never hold the key.
		remote := c.Proxy.Remote
		defOpts = append(defOpts, model.WithLoadGRPCOptionsFinalizer(func(ctx context.Context, o *pb.ModelOptions) error {
			return applyProxyRemoteKey(ctx, remote, o)
		}))
	}

	defOpts = append(defOpts, model.EnableParallelRequests)

	if c.GRPC.Attempts != 0 {
		defOpts = append(defOpts, model.WithGRPCAttempts(c.GRPC.Attempts))
	}

	if c.GRPC.AttemptsSleepTime != 0 {
		defOpts = append(defOpts, model.WithGRPCAttemptsDelay(c.GRPC.AttemptsSleepTime))
	}

	for k, v := range so.ExternalGRPCBackends {
		defOpts = append(defOpts, model.WithExternalBackend(model.ResolveBrandName(k), v))
	}

	// The estimate reads the model files and is needed only for a load, so
	// it runs only then. ModelOptions runs for every request.
	modelsPath := so.SystemState.Model.ModelsPath
	defOpts = append(defOpts, model.WithModelSizeEstimate(func() int64 {
		return estimateModelSizeBytes(c, modelsPath)
	}))

	if so.VRAMRequirementEviction && c.VRAMRequirement != nil {
		if req, err := c.ResolveVRAMRequirement(); err != nil {
			// Invalid configs are rejected during Validate(); log at Debug here
			// so a bypassed config does not spam warnings on every request.
			xlog.Debug("Ignoring invalid vram_requirement",
				"model", c.ModelID(), "error", err)
		} else if !req.IsZero() {
			defOpts = append(defOpts, model.WithVRAMRequirement(req))
		}
	}

	if c.Environment != nil && len(c.Environment) > 0 {
		defOpts = append(defOpts, model.WithEnvVars(c.Environment))
	}

	return append(defOpts, opts...)
}

func getSeed(c config.ModelConfig) int32 {
	var seed int32 = config.RAND_SEED

	if c.Seed != nil {
		seed = int32(*c.Seed)
	}

	if seed == config.RAND_SEED {
		seed = rand.Int32()
	}

	return seed
}

// DefaultContextSize and DefaultBatchSize are the backend's fallbacks when a
// model config leaves them unset. Exported so callers that must respect the
// effective decode window — notably the router's prompt trimmer — resolve the
// same numbers grpcModelOpts does instead of guessing. The values are owned by
// core/config (single source of truth shared with the config default tiers).
const (
	DefaultContextSize = config.DefaultContextSize
	DefaultBatchSize   = config.DefaultPhysicalBatch
)

// EffectiveContextSize is the context window the backend will run with: the
// configured value, or DefaultContextSize when unset. A negative value (the
// context_size: -1 auto-max sentinel) that survived config resolution, e.g. on
// a backend that never ran the GGUF resolver, is clamped here so a negative
// n_ctx never reaches a backend.
func EffectiveContextSize(c config.ModelConfig) int {
	if c.ContextSize != nil && *c.ContextSize > 0 {
		return *c.ContextSize
	}
	return DefaultContextSize
}

// EffectiveRequestContextSize is the most tokens one request can use. It
// differs from EffectiveContextSize only for llama.cpp with parallel slots and
// the KV cache not unified ("kv_unified:false"): llama.cpp then gives each slot
// n_ctx/n_parallel, padded up to a multiple of 256 (llama-context.cpp). With the
// unified cache (the grpc-server default) every slot may use all of n_ctx.
//
// Clients read this through /v1/models/capabilities to budget a request, so it
// must be the per-request limit, not the size of the whole KV cache.
//
// Zero means unknown (a proxied model without context_size): callers must not
// limit or refuse a request on it.
func EffectiveRequestContextSize(c config.ModelConfig) int {
	// A chain answers from any target, so a request must fit the smallest.
	if targets := c.ChainTargets(); len(targets) > 0 {
		smallest := 0
		for _, t := range targets {
			if t.ContextSize == nil {
				t.ContextSize = c.ContextSize
			}
			// A target of unknown window cannot bound the chain.
			if n := EffectiveRequestContextSize(t); n > 0 && (smallest == 0 || n < smallest) {
				smallest = n
			}
		}
		return smallest
	}
	if c.ContextWindowUnknown() {
		return 0
	}
	ctx := EffectiveContextSize(c)
	parallel, unified := 1, true
	for _, o := range c.Options {
		k, v, ok := strings.Cut(o, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "parallel", "n_parallel":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				parallel = n
			}
		case "kv_unified", "unified_kv":
			switch v {
			case "false", "0", "no", "off", "disabled":
				unified = false
			}
		}
	}
	if unified || parallel <= 1 {
		return ctx
	}
	const pad = 256
	return (ctx/parallel + pad - 1) / pad * pad
}

// localGPU resolves the device that will run the model, for single-pass batch
// sizing. It is a package var so tests inject a deterministic device; production
// reads config.LocalGPU, whose detection is sync.Once-cached in xsysinfo — so the
// per-request call from the router's prompt trimmer (modelTokenTrim) stays cheap.
var localGPU = config.LocalGPU

// EffectiveBatchSize is the single-decode batch the backend will run with.
// Score, embedding and rerank all process the whole input in one pass: score
// decodes prompt+candidate (asserts n_tokens <= n_batch), and embedding/rerank
// pool over the full sequence in one physical batch (n_ubatch). Ideally the batch
// covers the whole context so any input that fits the context fits one pass,
// avoiding both the GGML_ASSERT crash and the "input is too large to process"
// error — BUT a full ctx-sized n_ubatch makes the per-device CUDA compute buffer
// multi-GiB (it scales ~ n_ubatch * n_ctx and can't be split across GPUs), so a
// large-context embedding model aborts on load with free VRAM to spare (#10485).
// So we cap the batch to the largest that fits the per-device VRAM headroom; an
// input longer than that cap is the accepted tradeoff (it can't be pooled in one
// pass, but the load no longer OOMs). Explicit `batch:` always wins.
func EffectiveBatchSize(c config.ModelConfig) int {
	if c.Batch != 0 {
		return c.Batch
	}
	singlePass := c.HasUsecases(config.FLAG_SCORE) ||
		c.HasUsecases(config.FLAG_EMBEDDINGS) ||
		c.HasUsecases(config.FLAG_RERANK)
	if ctx := EffectiveContextSize(c); singlePass && ctx > DefaultBatchSize {
		return config.SinglePassBatchForContext(localGPU(), ctx)
	}
	return DefaultBatchSize
}

// withCompanionArtifactOptions surfaces each resolved companion snapshot to the
// backend as "<artifact name>:<snapshot path>", reusing the key:value option
// convention backends already parse.
//
// The value is deliberately relative to the models directory and deliberately
// not persisted to the config YAML. It is derived from a content-addressed cache
// key that only exists after the artifact resolves, so a static gallery override
// could not carry it, and a persisted copy would rot the moment a re-resolve
// produced a new key. Staying relative also lets a remote worker resolve it
// under its own ModelPath after staging rewrites the model root.
//
// An option the author set explicitly always wins: pinning a companion to a
// local checkout has to beat the managed snapshot.
func withCompanionArtifactOptions(options []string, artifacts []modelartifacts.Spec) []string {
	configured := make(map[string]struct{}, len(options))
	for _, option := range options {
		if name, _, found := strings.Cut(option, ":"); found {
			configured[name] = struct{}{}
		}
	}

	// Copy before appending: opts.Options would otherwise share (and could
	// reallocate away from) the config's own slice.
	combined := slices.Clone(options)
	for _, artifact := range artifacts {
		if artifact.Target != modelartifacts.TargetCompanion || artifact.Resolved == nil {
			continue
		}
		if _, exists := configured[artifact.Name]; exists {
			xlog.Debug("keeping the configured companion option over the managed snapshot", "artifact", artifact.Name)
			continue
		}
		snapshot, err := modelartifacts.RelativeSnapshotPath(artifact.Resolved.CacheKey)
		if err != nil {
			xlog.Warn("skipping companion artifact with an unusable cache key", "artifact", artifact.Name, "error", err)
			continue
		}
		combined = append(combined, artifact.Name+":"+snapshot)
	}
	return combined
}

func grpcModelOpts(c config.ModelConfig, modelPath string) *pb.ModelOptions {
	// Only the GGUF loader can mark an embedded head as automatic. Strip any
	// supplied marker on the cloned slice, including C-style token aliases.
	options := withCompanionArtifactOptions(c.Options, c.Artifacts)
	options = slices.DeleteFunc(options, func(option string) bool {
		key, _, _ := strings.Cut(strings.TrimLeft(option, ":"), ":")
		key, _, _ = strings.Cut(key, "\x00")
		return key == "localai_auto_mtp"
	})
	if c.AutomaticMTP() {
		options = append(options, "localai_auto_mtp:true")
	}

	ctxSize := EffectiveContextSize(c)
	b := EffectiveBatchSize(c)

	flashAttention := config.DefaultFlashAttention

	if c.FlashAttention != nil {
		flashAttention = *c.FlashAttention
	}

	f16 := false
	if c.F16 != nil {
		f16 = *c.F16
	}

	embeddings := false
	if c.Embeddings != nil {
		embeddings = *c.Embeddings
	}

	lowVRAM := false
	if c.LowVRAM != nil {
		lowVRAM = *c.LowVRAM
	}

	reranking := false
	if c.Reranking != nil {
		reranking = *c.Reranking
	}

	// An unset mmap goes out as true, the historic default, so backends that
	// do not read MMapManaged load as before; llama-cpp reads MMapManaged and
	// lets llama.cpp choose the load mode instead.
	mmap, mmapManaged := mmapOption(c)

	// Intel SYCL backend has issues with mmap enabled
	// See: https://github.com/mudler/LocalAI/issues/9012
	// Automatically disable mmap for Intel SYCL backends
	if c.Backend != "" {
		if strings.Contains(strings.ToLower(c.Backend), "intel") || strings.Contains(strings.ToLower(c.Backend), "sycl") {
			mmap, mmapManaged = false, false
			xlog.Info("Auto-disabling mmap for Intel SYCL backend", "backend", c.Backend)
		}
	}

	mmlock := false
	if c.MMlock != nil {
		mmlock = *c.MMlock
	}

	nGPULayers := config.DefaultNGPULayers
	if c.NGPULayers != nil {
		nGPULayers = *c.NGPULayers
	}

	triggers := make([]*pb.GrammarTrigger, 0)
	for _, t := range c.FunctionsConfig.GrammarConfig.GrammarTriggers {
		triggers = append(triggers, &pb.GrammarTrigger{
			Word: t.Word,
		})
	}

	engineArgsJSON := ""
	if len(c.EngineArgs) > 0 {
		buf, err := json.Marshal(c.EngineArgs)
		if err != nil {
			// ModelConfig.Validate() rejects unmarshalable engine_args at
			// config load, so reaching here means the validator was bypassed.
			// Silently dropping user-set options would change runtime behaviour
			// without warning — fail loud instead.
			panic(fmt.Sprintf("engine_args marshal failed for model %q: %v (Validate() should have caught this)", c.Model, err))
		}
		engineArgsJSON = string(buf)
	}

	opts := &pb.ModelOptions{
		CUDA:                 c.CUDA || c.Diffusers.CUDA,
		SchedulerType:        c.Diffusers.SchedulerType,
		GrammarTriggers:      triggers,
		PipelineType:         c.Diffusers.PipelineType,
		CFGScale:             c.CFGScale,
		LoraAdapter:          c.LoraAdapter,
		LoraScale:            c.LoraScale,
		LoraAdapters:         c.LoraAdapters,
		LoraScales:           c.LoraScales,
		F16Memory:            f16,
		LoraBase:             c.LoraBase,
		IMG2IMG:              c.Diffusers.IMG2IMG,
		CLIPModel:            c.Diffusers.ClipModel,
		CLIPSubfolder:        c.Diffusers.ClipSubFolder,
		Options:              options,
		Overrides:            c.Overrides,
		EngineArgs:           engineArgsJSON,
		EnableScore:          c.HasUsecases(config.FLAG_SCORE),
		CLIPSkip:             int32(c.Diffusers.ClipSkip),
		ControlNet:           c.Diffusers.ControlNet,
		OriginalConfigFile:   c.Diffusers.OriginalConfigFile,
		ContextSize:          int32(ctxSize),
		AutoContextTarget:    int32(c.AutoContextTargetUsed()),
		Seed:                 getSeed(c),
		NBatch:               int32(b),
		BatchManaged:         c.BatchIsManaged(),
		NoMulMatQ:            c.NoMulMatQ,
		DraftModel:           c.DraftModel,
		AudioPath:            c.AudioPath,
		Quantization:         c.Quantization,
		LoadFormat:           c.LoadFormat,
		GPUMemoryUtilization: c.GPUMemoryUtilization,
		TrustRemoteCode:      c.TrustRemoteCode,
		EnforceEager:         c.EnforceEager,
		SwapSpace:            int32(c.SwapSpace),
		MaxModelLen:          int32(c.MaxModelLen),
		TensorParallelSize:   int32(c.TensorParallelSize),
		DisableLogStatus:     c.DisableLogStatus,
		DType:                c.DType,
		// LimitMMPerPrompt vLLM
		LimitImagePerPrompt: int32(c.LimitMMPerPrompt.LimitImagePerPrompt),
		LimitVideoPerPrompt: int32(c.LimitMMPerPrompt.LimitVideoPerPrompt),
		LimitAudioPerPrompt: int32(c.LimitMMPerPrompt.LimitAudioPerPrompt),
		FlashAttention:      flashAttention,
		CacheTypeKey:        c.CacheTypeK,
		CacheTypeValue:      c.CacheTypeV,
		NoKVOffload:         c.NoKVOffloading,
		YarnExtFactor:       c.YarnExtFactor,
		YarnAttnFactor:      c.YarnAttnFactor,
		YarnBetaFast:        c.YarnBetaFast,
		YarnBetaSlow:        c.YarnBetaSlow,
		NGQA:                c.NGQA,
		RMSNormEps:          c.RMSNormEps,
		MLock:               mmlock,
		RopeFreqBase:        c.RopeFreqBase,
		RopeScaling:         c.RopeScaling,
		Type:                c.ModelType,
		RopeFreqScale:       c.RopeFreqScale,
		NUMA:                c.NUMA,
		Embeddings:          embeddings,
		Reranking:           reranking,
		LowVRAM:             lowVRAM,
		NGPULayers:          int32(nGPULayers),
		MMap:                mmap,
		MMapManaged:         mmapManaged,
		MainGPU:             c.MainGPU,
		Threads:             int32(*c.Threads),
		TensorSplit:         c.TensorSplit,
		// RWKV
		Tokenizer: c.Tokenizer,
	}

	if c.IsRemoteProxy() {
		opts.Proxy = &pb.ProxyOptions{
			UpstreamUrl:           c.Proxy.UpstreamURL,
			Mode:                  c.Proxy.Mode,
			Provider:              c.Proxy.Provider,
			ApiKey:                c.Proxy.APIKey,
			ApiKeyEnv:             c.Proxy.APIKeyEnv,
			ApiKeyFile:            c.Proxy.APIKeyFile,
			UpstreamModel:         c.Proxy.UpstreamModel,
			RequestTimeoutSeconds: int32(c.Proxy.RequestTimeoutSeconds),
			CachePrompt:           c.Proxy.CachePrompt,
		}
		// localai-proxy calls a LocalAI that knows the model by name, so an
		// unset upstream_model means this config's name, the same derivation
		// failover.UpstreamModel uses. Not for cloud-proxy: its translate mode
		// falls back to parameters.model and passthrough keeps the client's
		// model when upstream_model is empty.
		if c.Backend == model.LocalAIProxyBackend && opts.Proxy.UpstreamModel == "" {
			opts.Proxy.UpstreamModel = c.Name
		}
	}

	if c.MMProj != "" {
		opts.MMProj = filepath.Join(modelPath, c.MMProj)
	}

	// Resolve draft_model against the models directory, mirroring the
	// handling of parameters.model and mmproj. Always joining (without an
	// IsAbs shortcut) prevents user-supplied configs from pointing the
	// backend at arbitrary host files via an absolute path.
	if c.DraftModel != "" {
		opts.DraftModel = filepath.Join(modelPath, c.DraftModel)
	}

	// Add environment variables from model configuration
	if c.Environment != nil && len(c.Environment) > 0 {
		opts.EnvVars = make(map[string]string)
		for k, v := range c.Environment {
			opts.EnvVars[k] = v
		}
	}

	return opts
}

// applyProxyRemoteKey sets the upstream key of a remote in the
// load options. In distributed mode the backend runs on a worker that cannot
// read the remote store, so the frontend passes the key itself. The key is
// bound to the address of the remote: options whose upstream_url is not
// below it get no key and the load fails.
func applyProxyRemoteKey(ctx context.Context, remote string, o *pb.ModelOptions) error {
	if o.Proxy == nil {
		return nil
	}
	key, err := config.ResolveProxyRemoteKey(ctx, remote, o.Proxy.UpstreamUrl)
	if err != nil {
		return err
	}
	o.Proxy.ApiKey = key
	o.Proxy.ApiKeyEnv = ""
	o.Proxy.ApiKeyFile = ""
	return nil
}

// ModelConfigGetter reads a model config by name.
type ModelConfigGetter interface {
	GetModelConfig(name string) (config.ModelConfig, bool)
}

// LoadOptionsFinalizer returns the function that the distributed router runs
// on a copy of the load options right before it sends a load to a worker, for
// a fresh load and for a replay of stored options alike. The router stores
// the options without any key, so this puts the key back: from the remote
// store (with the address check) for a model with proxy.remote, or from the
// model config for a model with an inline api_key. Reading the current model
// config and the remote store at send time means a rotated key or a removed
// remote takes effect on the next load.
func LoadOptionsFinalizer(configs ModelConfigGetter) func(ctx context.Context, modelID string, o *pb.ModelOptions) error {
	return func(ctx context.Context, modelID string, o *pb.ModelOptions) error {
		if o == nil || o.Proxy == nil || configs == nil {
			return nil
		}
		cfg, ok := configs.GetModelConfig(modelID)
		if !ok || !cfg.IsRemoteProxy() {
			return nil
		}
		if cfg.Proxy.Remote != "" {
			return applyProxyRemoteKey(ctx, cfg.Proxy.Remote, o)
		}
		if o.Proxy.ApiKey == "" && cfg.Proxy.APIKey != "" {
			o.Proxy.ApiKey = cfg.Proxy.APIKey
		}
		return nil
	}
}

// withRequestPrivacy drops every cache that would outlive a request that may
// not keep content: the prompt cache file of the model goes, and the backend
// is told with NoPromptCache (see backend.proto).
func withRequestPrivacy(ctx context.Context, opts *pb.PredictOptions) {
	if privacy.Allows(ctx, privacy.StoreContent) {
		return
	}
	opts.NoPromptCache = true
	opts.PromptCachePath = ""
	opts.PromptCacheAll = false
	opts.PromptCacheRO = false
}

// withRequestPriority sets the priority class of the request (see
// core/priority). The class comes from the context only: request Metadata is
// merged into the options later and is the caller's to write, so it must never
// decide the class.
func withRequestPriority(ctx context.Context, opts *pb.PredictOptions) {
	opts.Priority = int32(priority.Of(ctx))
}

// withPromptCacheSalt sets the salt of the disk prompt cache namespace of the
// request (see core/promptcache). The namespace comes from the context only,
// which the request middleware fills from the authenticated principal:
// request Metadata is merged later and is the caller's to write, so it must
// never decide whose cache a request reads. A request that may not keep
// content still carries the salt: the backend keeps it in RAM only.
func withPromptCacheSalt(ctx context.Context, opts *pb.PredictOptions, c config.ModelConfig, o *config.ApplicationConfig) {
	opts.PromptCacheSalt = promptCacheSalt(ctx, c, o)
}

func promptCacheSalt(ctx context.Context, c config.ModelConfig, o *config.ApplicationConfig) string {
	ns := promptcache.NamespaceFrom(ctx)
	if o != nil && config.PromptCacheShared(c.Options, o.PromptCache) {
		ns = promptcache.Shared
	}
	return promptcache.Salt(ns)
}

// withPromptCacheHint names the disk prompt cache entries of the request for
// the distributed router, which asks the picked node to fetch them from the
// cluster copy. There is no hint when the copy is off, for a model that is kept
// out of it or has its disk tier off, and for a request that may not keep content. The prompt length is a
// rough estimate, four bytes to a token: it only weighs a wait.
func withPromptCacheHint(ctx context.Context, c config.ModelConfig, o *config.ApplicationConfig, prompt string) context.Context {
	if o == nil || !o.PromptCache.Cluster || o.PromptCache.DiskDisabled ||
		!config.UsesLlamaCppServingOptions(c.Backend) || !config.PromptCacheModelCluster(c.Options) ||
		!config.PromptCacheModelDisk(c.Options) ||
		!privacy.Allows(ctx, privacy.StoreContent) {
		return ctx
	}
	return distributedhdr.WithPromptCacheHint(ctx, distributedhdr.PromptCacheHint{
		NSID:         promptcache.NSID(promptCacheSalt(ctx, c, o)),
		PromptTokens: int64(len(prompt) / 4),
	})
}

func gRPCPredictOpts(c config.ModelConfig, modelPath string) *pb.PredictOptions {
	promptCachePath := ""
	if c.PromptCachePath != "" {
		p := filepath.Join(modelPath, c.PromptCachePath)
		err := os.MkdirAll(filepath.Dir(p), 0750)
		if err == nil {
			promptCachePath = p
		} else {
			xlog.Error("error creating prompt cache folder", "error", err, "promptCachePath", promptCachePath)
		}
	}

	// TopK may be nil after SetDefaults for backends that don't use llama.cpp's
	// top_k=40 default (issue #6632, e.g. mlx). proto3 int32 can't be unset, so
	// send 0 — the value mlx actually wants (top-k disabled).
	var topK int32
	if c.TopK != nil {
		topK = int32(*c.TopK)
	}

	pbOpts := &pb.PredictOptions{
		// c.Model, not c.ModelID()/c.ModelFileName(): this must be the SAME
		// expression ModelOptions feeds to model.WithModel, which is what the
		// backend receives as ModelOptions.Model at LoadModel time. Both are
		// read from this same config value, so the backend's equality check
		// cannot false-reject. See PredictOptions.ModelIdentity in
		// backend/backend.proto and #10952.
		ModelIdentity:       c.Model,
		Temperature:         float32(*c.Temperature),
		TopP:                float32(*c.TopP),
		NDraft:              c.NDraft,
		TopK:                topK,
		MinP:                float32(*c.MinP),
		Tokens:              int32(*c.Maxtokens),
		Threads:             int32(*c.Threads),
		PromptCacheAll:      *c.PromptCacheAll,
		PromptCacheRO:       c.PromptCacheRO,
		PromptCachePath:     promptCachePath,
		F16KV:               *c.F16,
		DebugMode:           *c.Debug,
		Grammar:             c.Grammar,
		NegativePromptScale: c.NegativePromptScale,
		RopeFreqBase:        c.RopeFreqBase,
		RopeFreqScale:       c.RopeFreqScale,
		NegativePrompt:      c.NegativePrompt,
		Mirostat:            int32(*c.LLMConfig.Mirostat),
		MirostatETA:         float32(*c.LLMConfig.MirostatETA),
		MirostatTAU:         float32(*c.LLMConfig.MirostatTAU),
		Debug:               *c.Debug,
		StopPrompts:         c.StopWords,
		Repeat:              int32(c.RepeatLastN),
		FrequencyPenalty:    float32(c.FrequencyPenalty),
		PresencePenalty:     float32(c.PresencePenalty),
		Penalty:             float32(c.RepeatPenalty),
		NKeep:               int32(c.Keep),
		Batch:               int32(c.Batch),
		IgnoreEOS:           c.IgnoreEOS,
		Seed:                getSeed(c),
		MLock:               *c.MMlock,
		MMap:                mmapEnabled(c),
		MainGPU:             c.MainGPU,
		TensorSplit:         c.TensorSplit,
		TailFreeSamplingZ:   float32(*c.TFZ),
		TypicalP:            float32(*c.TypicalP),
	}

	metadata := map[string]string{}
	if c.ReasoningConfig.DisableReasoning != nil {
		if *c.ReasoningConfig.DisableReasoning {
			metadata["enable_thinking"] = "false"
		} else {
			metadata["enable_thinking"] = "true"
		}
	}
	// Forward the effective reasoning effort so the backend can pass it to the
	// jinja chat template (chat_template_kwargs.reasoning_effort) — the lever
	// models like gpt-oss / LFM2.5 actually read, distinct from enable_thinking.
	if c.ReasoningEffort != "" {
		metadata["reasoning_effort"] = c.ReasoningEffort
	}
	// Client request metadata overrides the server-derived reasoning levers and
	// reaches every backend through these standalone string keys (Python backends
	// read them directly). The reserved blob key is server-owned and skipped.
	for k, v := range c.RequestMetadata {
		if k == "chat_template_kwargs" || k == llguidanceGrammarMetadataKey || k == responseFormatMetadataKey {
			continue
		}
		metadata[k] = v
	}
	// Build the generic chat_template_kwargs blob (model config map + coerced
	// metadata) for llama.cpp and write it LAST so a client cannot clobber it.
	blob := c.ResolveChatTemplateKwargs(metadata)
	// A model default of "none" must not undo a request's enable_thinking=true.
	// It can come from reasoning_effort or from the chat_template_kwargs map.
	if effort, ok := blob["reasoning_effort"].(string); ok && c.DefaultEffortOverridden(effort) {
		delete(blob, "reasoning_effort")
		delete(metadata, "reasoning_effort")
	}
	// Translate the effort into the chat template's own vocabulary only now:
	// enable_thinking above was derived from the requested level, so e.g.
	// none->off still yields enable_thinking=false next to reasoning_effort=off.
	if effort, ok := metadata["reasoning_effort"]; ok {
		metadata["reasoning_effort"] = c.MapReasoningEffort(effort)
	}
	if effort, ok := blob["reasoning_effort"].(string); ok {
		blob["reasoning_effort"] = c.MapReasoningEffort(effort)
	}
	if len(blob) > 0 {
		b, err := json.Marshal(blob)
		if err != nil {
			xlog.Warn("failed to marshal chat_template_kwargs", "error", err)
		} else {
			metadata["chat_template_kwargs"] = string(b)
		}
	}
	// The llguidance form of a grammar LocalAI built from a JSON schema. The
	// llama.cpp backend uses it instead of the GBNF grammar when its build has
	// llguidance and grammar_engine allows it; other backends ignore it. Set
	// after chat_template_kwargs so it never enters the template variables.
	if llg := c.LLGuidanceGrammar(); llg != "" {
		metadata[llguidanceGrammarMetadataKey] = llg
	}
	// Forward serialized response_format when Grammar was built from it so backends
	// whose Jinja chat templates generate thinking-aware output constraints (llama-cpp)
	// can preserve reasoning before applying the JSON constraint.
	if c.ResponseFormatGrammar && c.ResponseFormatMap != nil {
		b, err := json.Marshal(c.ResponseFormatMap)
		if err != nil {
			xlog.Warn("failed to marshal response_format", "error", err)
		} else {
			metadata[responseFormatMetadataKey] = string(b)
		}
	}
	pbOpts.Metadata = metadata

	// Logprobs and TopLogprobs are set by the caller if provided
	return pbOpts
}

// mergeRequestMetadata lets request metadata override config defaults, except
// for the keys gRPCPredictOpts derives from the grammar and response_format:
// backends constrain output from those, so they must not come from the client.
func mergeRequestMetadata(opts *pb.PredictOptions, metadata map[string]string) {
	for k, v := range metadata {
		if k == llguidanceGrammarMetadataKey || k == responseFormatMetadataKey {
			continue
		}
		opts.Metadata[k] = v
	}
}

// llguidanceGrammarMetadataKey is the PredictOptions metadata key of the
// llguidance form of the grammar (backend/cpp/llama-cpp/grammar_engine.h).
const llguidanceGrammarMetadataKey = "llguidance_grammar"

// responseFormatMetadataKey carries the serialized OpenAI response_format map
// when Grammar was derived from it (backend/cpp/llama-cpp/grammar_engine.h).
const responseFormatMetadataKey = "response_format"

// mmapOption returns the mmap value to send to a backend and whether LocalAI
// chose it (the model config leaves mmap unset) rather than the user.
func mmapOption(c config.ModelConfig) (mmap, managed bool) {
	if c.MMap == nil {
		return true, true
	}
	return *c.MMap, false
}

func mmapEnabled(c config.ModelConfig) bool {
	mmap, _ := mmapOption(c)
	return mmap
}
