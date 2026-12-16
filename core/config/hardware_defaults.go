package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

// HardwareDefaultsDisabled reports whether hardware auto-tuning is turned off via
// LOCALAI_DISABLE_HARDWARE_DEFAULTS=true (mirrors LOCALAI_DISABLE_GUESSING). When
// set, ApplyHardwareDefaults and the distributed router's node tuning are
// skipped entirely, so the backend runs llama.cpp's stock batch/parallel
// behavior — an escape hatch for users who want predictable, un-tuned defaults.
func HardwareDefaultsDisabled() bool {
	// Read directly like the sibling LOCALAI_DISABLE_GUESSING toggle in
	// hooks_llamacpp.go: these config-layer heuristic switches run deep in the
	// defaults pipeline with no ApplicationConfig in scope to plumb through.
	//nolint:forbidigo // config-layer heuristic toggle, mirrors LOCALAI_DISABLE_GUESSING
	return os.Getenv("LOCALAI_DISABLE_HARDWARE_DEFAULTS") == "true"
}

// Hardware-driven model-config defaults.
//
// This sits alongside the other config overriders (ApplyInferenceDefaults for
// model families, guessDefaultsFromFile for GGUF/NGPULayers): they all
// heuristically fill ModelConfig values the user left unset. Hardware tuning is
// the same domain — "adjust the config from the device that will run it" — so
// it lives here rather than scattered into the backend or a separate package.
//
// The heuristics are parameterized on a GPU descriptor (not on direct
// detection) so they apply in both deployment shapes: SetDefaults passes the
// LocalGPU on a single host, and the distributed router passes the *selected
// node's* reported GPU before loading there (the frontend that loaded the
// config may have no GPU at all).

// GPU describes the device that will run a model.
type GPU struct {
	// Vendor is "nvidia", "amd", … (matches xsysinfo vendor constants).
	Vendor string
	// ComputeCapability is the NVIDIA compute capability as "major.minor"
	// (e.g. "12.1" for GB10 / DGX Spark). Empty for non-NVIDIA / unknown.
	ComputeCapability string
	// VRAM is total device memory in bytes (0 = unknown).
	VRAM uint64
	// UnifiedMemory is true when the GPU shares the system memory (GB10,
	// Thor, Apple silicon, integrated GPUs) instead of having its own.
	UnifiedMemory bool
}

// Physical batch (n_batch / n_ubatch) defaults.
const (
	// DefaultPhysicalBatch is the conservative default when no hardware-specific
	// tuning applies. core/backend.DefaultBatchSize references this (single source).
	DefaultPhysicalBatch = 512
	// BlackwellPhysicalBatch is the default on the shared-memory NVIDIA
	// Blackwell parts it was measured on: GB10 / DGX Spark (sm_121) and Thor
	// (sm_110). A larger physical batch materially lifts MoE prefill there
	// (per-expert GEMM tiles fill better); measured on a GB10 with
	// Qwen3-30B-A3B to saturate around 2048. A discrete card (RTX 50, RTX PRO,
	// sm_120) keeps DefaultPhysicalBatch: nobody measured it there, and the
	// compute buffer it adds comes out of the card's own VRAM (issue #10485).
	BlackwellPhysicalBatch = 2048
)

// IsNVIDIABlackwell reports whether the GPU is in the NVIDIA Blackwell consumer
// family (sm_12x). Datacenter Blackwell (B100/B200/GB200, sm_100 / cc 10.0)
// reports a different compute capability and is intentionally not matched.
func (g GPU) IsNVIDIABlackwell() bool {
	maj, _ := parseComputeCapability(g.ComputeCapability)
	return maj >= 12
}

// IsNVIDIAThor reports whether the GPU is a Jetson Thor (sm_110, compute
// capability 11.x), an integrated Blackwell part with unified memory. On Thor
// a physical batch of 2048 raised prompt processing of gpt-oss-20b (MoE) by
// 23% over 512 and left a dense Qwen3-8B within +2%, as on GB10.
func (g GPU) IsNVIDIAThor() bool {
	maj, _ := parseComputeCapability(g.ComputeCapability)
	return maj == 11
}

// raisesPhysicalBatch reports whether the GPU gets BlackwellPhysicalBatch:
// only a Blackwell or Thor GPU that shares the system memory, as on the GB10
// and the Thor where the batch was measured. LocalAI otherwise leaves the
// batch to its conservative default.
func (g GPU) raisesPhysicalBatch() bool {
	return g.UnifiedMemory && (g.IsNVIDIABlackwell() || g.IsNVIDIAThor())
}

// Compute-buffer headroom guard for the raised physical batch.
//
// Raising n_ubatch grows the CUDA *compute buffer* (the scratch for the forward
// graph), which is allocated PER DEVICE — it does not benefit from a second GPU
// the way weights or KV (which are split across devices) do. The buffer scales
// ~linearly with n_ubatch * n_ctx, so a large context turns the GB10-tuned
// ub2048 into multi-GiB of extra scratch that must fit on a SINGLE card. On a
// 16 GiB consumer Blackwell with a 200k context that overflows (issue #10485),
// even though the GB10 it was measured on (128 GiB unified memory) had room.
//
// These constants size a conservative guard: only raise the batch when the
// extra scratch fits the per-device VRAM ceiling.
const (
	// computeBufferBytesPerCell approximates the CUDA compute-buffer cost of one
	// (n_ubatch * n_ctx) cell. Derived from an observed allocation (ub2048 *
	// ctx204800 ~= 4.5 GiB => ~11 B/cell) and rounded up to 16 for margin, since
	// the real cost also grows with model width (heads / embedding dim) which we
	// don't know at config time. The VRAM estimate of the model editor uses the
	// same figure, so it lives in pkg/vram.
	computeBufferBytesPerCell = vram.ComputeBufferBytesPerCell
	// blackwellBatchHeadroomDivisor caps the extra compute buffer from raising the
	// physical batch at VRAM/divisor. /4 keeps the bulk of a device for weights +
	// KV, which already dominate VRAM use.
	blackwellBatchHeadroomDivisor = 4
)

// PhysicalBatch returns the canonical physical batch (n_batch/n_ubatch) for the
// given hardware class, ignoring context/VRAM headroom. Use
// PhysicalBatchForContext when a model context and per-device VRAM are known
// (the load paths) so the raised batch can't overflow a single device.
func PhysicalBatch(g GPU) int {
	if g.raisesPhysicalBatch() {
		return BlackwellPhysicalBatch
	}
	return DefaultPhysicalBatch
}

// PhysicalBatchForContext is PhysicalBatch gated on per-device VRAM headroom for
// the given context: it only raises the batch above the conservative default
// when the extra compute buffer (which is allocated on a single device and grows
// with n_ubatch * n_ctx) fits within blackwellBatchHeadroomDivisor of the GPU's
// VRAM. g.VRAM must be the PER-DEVICE ceiling (the smallest device on a
// multi-GPU host), not the summed total — the compute buffer can't be split.
//
// VRAM 0 (unknown) stays conservative rather than risk a per-device OOM; the
// GB10 / unified-memory path reports system RAM, so it still clears the guard.
func PhysicalBatchForContext(g GPU, ctx int) int {
	if !g.raisesPhysicalBatch() {
		return DefaultPhysicalBatch
	}
	if g.VRAM == 0 {
		return DefaultPhysicalBatch
	}
	if largeContextForDevice(g, ctx) {
		return DefaultPhysicalBatch
	}
	return BlackwellPhysicalBatch
}

// largeContextForDevice reports whether the given context is large relative to
// the per-device VRAM ceiling — the shared "tight single-model fit" signal that
// suppresses BOTH throughput-oriented defaults (the Blackwell batch boost and
// the concurrency slot count). It sizes the extra compute-buffer scratch a
// raised batch would need at this context (which grows ~n_ubatch * n_ctx and
// is allocated per device) and asks whether it overflows a fraction of the
// device VRAM; when it does, the device has no headroom to spend on throughput
// and the conservative defaults must hold (issue #10485).
//
// g.VRAM must be the PER-DEVICE ceiling (the smallest device on a multi-GPU
// host). VRAM 0 (unknown) is treated as not-large so detection gaps don't
// silently disable the defaults.
func largeContextForDevice(g GPU, ctx int) bool {
	if g.VRAM == 0 {
		return false
	}
	if ctx <= 0 {
		ctx = DefaultContextSize
	}
	extra := uint64(ctx) * uint64(BlackwellPhysicalBatch-DefaultPhysicalBatch) * computeBufferBytesPerCell
	return extra > g.VRAM/blackwellBatchHeadroomDivisor
}

// SinglePassBatchForContext caps the physical batch (n_batch / n_ubatch) for a
// single-pass load — embedding, score and rerank all decode/pool the whole input
// in ONE physical batch, so they want a batch >= the input length to avoid the
// GGML_ASSERT(n_tokens <= n_batch) abort and the "input is too large to process"
// error. The naive choice is batch == context, but n_ubatch == context turns the
// per-device CUDA compute buffer (which scales ~ n_ubatch * n_ctx and is NOT
// split across GPUs) into multi-GiB of scratch that must fit on a SINGLE card, so
// a large-context embedding model aborts on load (exitCode=-1) even with plenty
// of free VRAM — the same #10485 root cause the Blackwell batch boost guards
// against, which the single-pass path previously bypassed entirely.
//
// So instead of the full context we return the LARGEST batch whose compute buffer
// fits the per-device VRAM headroom (VRAM / blackwellBatchHeadroomDivisor),
// clamped to [DefaultPhysicalBatch, ctx]. The tradeoff: an input longer than the
// returned cap can no longer be pooled in a single pass — but a batch that OOMs
// the device processes nothing at all.
//
// g.VRAM must be the PER-DEVICE ceiling (smallest device on a multi-GPU host).
// VRAM 0 (unknown — CPU-only or a detection gap) returns the full context,
// preserving the original single-pass behavior (batch follows context): the cap
// is a DOWNWARD safety that only engages when the per-device ceiling is known.
// Returning a smaller batch on unknown VRAM would re-break single-pass pooling
// (n_tokens > n_batch) and over-trim score/embed/rerank inputs, with no OOM
// benefit on CPU where the buffer lives in system RAM.
func SinglePassBatchForContext(g GPU, ctx int) int {
	if ctx <= DefaultPhysicalBatch {
		return DefaultPhysicalBatch
	}
	if g.VRAM == 0 {
		return ctx
	}
	perBatchCell := uint64(ctx) * computeBufferBytesPerCell
	if perBatchCell == 0 {
		return DefaultPhysicalBatch
	}
	batchCap := int(g.VRAM / blackwellBatchHeadroomDivisor / perBatchCell)
	if batchCap < DefaultPhysicalBatch {
		return DefaultPhysicalBatch
	}
	if batchCap > ctx {
		return ctx
	}
	return batchCap
}

// IsManagedPhysicalBatch reports whether n is a value PhysicalBatch assigns.
// Callers that re-tune a value chosen by an upstream host (the distributed
// router correcting the frontend's guess) use this to avoid clobbering an
// explicit user batch such as 1024.
func IsManagedPhysicalBatch(n int) bool {
	return n == DefaultPhysicalBatch || n == BlackwellPhysicalBatch
}

// Parallel-slot (n_parallel) VRAM tiers. llama.cpp serializes requests at
// n_parallel=1 (the backend default) and only auto-enables continuous batching
// when n_parallel > 1 — so a single-slot default makes concurrent requests
// queue. We default a slot count by GPU size so multi-user serving works out of
// the box. With the backend's unified KV cache the slots SHARE the context
// budget, so more slots add concurrency without multiplying KV memory.
const (
	parallelSlotsVRAMHigh = uint64(32) << 30 // >=32 GiB -> 8 slots
	parallelSlotsVRAMMid  = uint64(8) << 30  // >=8 GiB  -> 4 slots
	parallelSlotsVRAMLow  = uint64(4) << 30  // >=4 GiB  -> 2 slots
)

// DefaultParallelSlots returns the n_parallel default for the given GPU. Returns
// 1 (no concurrency) when VRAM is unknown or too small, so we never change
// behavior on CPU-only / tiny devices.
func DefaultParallelSlots(g GPU) int {
	switch {
	case g.VRAM >= parallelSlotsVRAMHigh:
		return 8
	case g.VRAM >= parallelSlotsVRAMMid:
		return 4
	case g.VRAM >= parallelSlotsVRAMLow:
		return 2
	default:
		return 1
	}
}

// ParallelSlotsForContext is DefaultParallelSlots gated on per-device VRAM
// headroom for the given context. A large context already claims most of a
// single device's VRAM (the KV cache plus the per-slot compute/checkpoint
// scratch that scales with n_seq_max), so defaulting multiple slots there
// pushes a tight single-model fit into per-device CUDA OOM (issue #10485): the
// model loads but the final allocation (e.g. an MTP draft context's KV cache)
// overflows the tighter card by a few hundred MiB. Returns 1 (no concurrency)
// in that tight regime, otherwise the VRAM-scaled DefaultParallelSlots.
//
// g.VRAM must be the PER-DEVICE ceiling (smallest device on a multi-GPU host).
// It shares largeContextForDevice with the batch boost so both throughput
// defaults are suppressed together; the GB10 / unified-memory path reports
// system RAM and so keeps full concurrency even at large contexts.
func ParallelSlotsForContext(g GPU, ctx int) int {
	slots := DefaultParallelSlots(g)
	if slots <= 1 || g.VRAM == 0 {
		return slots
	}
	if largeContextForDevice(g, ctx) {
		return 1
	}
	return slots
}

// EnsureParallelOptionForContext appends a VRAM-scaled "parallel:N" backend
// option when the model doesn't already set one and the GPU warrants (and has
// headroom for) concurrency at this context. Returns the possibly-extended
// options. Shared by the single-host config path (ApplyHardwareDefaults) and
// the distributed router (per selected node).
//
// On a known GPU without room for more slots it appends "parallel:1": the
// llama.cpp backend's paged serving, on by default, raises an unset slot
// count to 8, which would bring back the per-device OOM of issue #10485.
// With no GPU (VRAM unknown, e.g. CPU) the backend default applies.
func EnsureParallelOptionForContext(opts []string, gpu GPU, ctx int) []string {
	return EnsureParallelOptionForModel(opts, gpu, ctx, 0)
}

// EnsureParallelOption is EnsureParallelOptionForContext with no known context
// (defaults to DefaultContextSize, which clears the headroom gate on any device
// large enough to warrant concurrency). Kept for callers without a model
// context.
func EnsureParallelOption(opts []string, gpu GPU) []string {
	return EnsureParallelOptionForContext(opts, gpu, 0)
}

// hasParallelOption reports whether the model already sets parallel/n_parallel
// so we never override an explicit value (helper shared with serving_defaults.go).
func hasParallelOption(opts []string) bool {
	return backendOptionSet(opts, "parallel", "n_parallel")
}

// HasParallelOption reports whether opts already carry a parallel or
// n_parallel backend option, whatever its value.
func HasParallelOption(opts []string) bool { return hasParallelOption(opts) }

// localGPU builds a GPU descriptor from local detection, used by SetDefaults on
// a single host (the distributed router builds it from the selected node's
// reported info instead). It is a package var so tests can inject a
// deterministic device — detection does a live nvidia-smi call.
var localGPU = func() GPU {
	vendor, vram := localGPUProbe.get()
	return GPU{
		Vendor:            vendor,
		ComputeCapability: xsysinfo.NVIDIAComputeCapability(),
		VRAM:              budgetedVRAM(vram),
		UnifiedMemory:     localUnifiedMemory(),
	}
}

// localUnifiedMemory reports whether this host's GPU shares the system memory
// (xsysinfo.DetectHostMemory: a discrete GPU wins over an integrated one, as in
// llama.cpp). Read once: it runs the vendor tools, and the devices do not
// change while the process runs. A host it cannot read counts as discrete,
// which keeps the conservative batch.
var localUnifiedMemory = sync.OnceValue(func() bool {
	return xsysinfo.DetectHostMemory().Kind == xsysinfo.MemoryKindUnified
})

// probeLocalGPU finds the GPU vendor and the physical VRAM of the smallest
// device. Use the SMALLEST device's VRAM, not the summed total: the
// parallel-slot tier and the batch headroom guard both reason about what fits
// on a single card, and per-device compute buffers can't be split across GPUs.
// Summing two 16 GiB cards into "32 GiB" is what over-provisioned multi-GPU
// hosts into OOM (issue #10485).
func probeLocalGPU() (string, uint64) {
	vendor, _ := xsysinfo.DetectGPUVendor()
	return vendor, xsysinfo.MinPerGPUTotalVRAM()
}

// localGPUProbeTTL is how long a GPU probe result is reused before it is
// probed again. SetDefaults runs for every request, and a probe can run
// nvidia-smi or another vendor tool and scan sysfs. The devices do not change
// while the process runs; the result expires anyway so that a GPU whose
// driver was not ready at the first probe is found later.
const localGPUProbeTTL = 30 * time.Second

var localGPUProbe = &gpuProbeCache{probe: probeLocalGPU, ttl: localGPUProbeTTL}

type gpuProbeCache struct {
	probe func() (vendor string, vram uint64)
	ttl   time.Duration

	mu         sync.Mutex
	at         time.Time
	vendor     string
	vram       uint64
	refreshing bool
}

// get returns the probed vendor and VRAM. Only the first call waits for the
// probe. After that, an expired result is still returned and one goroutine
// probes again in the background. A probe that runs nvidia-smi can take
// 100 ms or more, and every request waits behind the one that holds the lock.
// A refresh in the request path delays a burst of concurrent requests, or
// splits it, so the backend gets them in separate batches.
func (c *gpuProbeCache) get() (string, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() {
		c.vendor, c.vram = c.probe()
		c.at = time.Now()
	} else if !c.refreshing && time.Since(c.at) >= c.ttl {
		c.refreshing = true
		go c.refresh()
	}
	return c.vendor, c.vram
}

func (c *gpuProbeCache) refresh() {
	vendor, vram := c.probe()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vendor, c.vram, c.at, c.refreshing = vendor, vram, time.Now(), false
}

// budgetedVRAM applies the process VRAM budget, which runtime settings can
// change, to a physical VRAM figure, as xsysinfo.MinPerGPUVRAM does.
func budgetedVRAM(v uint64) uint64 {
	if v == 0 {
		return 0
	}
	capped, _ := xsysinfo.DefaultVRAMBudget().Apply(v, v)
	return capped
}

// LocalGPU exposes the locally-detected device descriptor to other packages
// (e.g. core/backend's single-pass batch sizing) so they resolve the same
// per-device VRAM this package's heuristics reason about. It goes through the
// injectable localGPU var, so a config-package test seam also affects callers.
func LocalGPU() GPU {
	return localGPU()
}

// ApplyHardwareDefaults fills ModelConfig values that depend on the target GPU
// and were left unset by the user. Currently: a larger physical batch on
// Blackwell. Explicit config always wins (we only touch zero values).
func ApplyHardwareDefaults(cfg *ModelConfig, gpu GPU) {
	if cfg == nil || HardwareDefaultsDisabled() {
		return
	}
	// Raise the physical batch on Blackwell only when the resulting compute
	// buffer fits the per-device VRAM at THIS model's context. Leaving Batch at 0
	// (rather than writing the default 512) preserves the downstream single-pass
	// sizing in core/backend.EffectiveBatchSize for embedding/score/rerank.
	ctx := DefaultContextSize
	if cfg.ContextSize != nil {
		ctx = *cfg.ContextSize
	}
	if cfg.Batch == 0 {
		if PhysicalBatchForContext(gpu, ctx) == BlackwellPhysicalBatch {
			cfg.Batch = BlackwellPhysicalBatch
			cfg.batchFromHardware = true
			xlog.Debug("[hardware_defaults] Blackwell GPU: defaulting physical batch",
				"batch", cfg.Batch, "compute_cap", gpu.ComputeCapability, "context", ctx, "vram_gib", gpu.VRAM>>30)
		}
	}

	// Enable concurrent serving by default on a capable GPU: without this the
	// llama.cpp backend runs n_parallel=1 and serializes multi-user requests
	// (continuous batching stays off). Unified KV means the slots share the
	// context budget, but a context large enough to fill a single device leaves
	// no room for the per-slot scratch, so the slot count is gated on per-device
	// headroom too (issue #10485). Explicit parallel/n_parallel always wins.
	//
	// parallel is a llama.cpp option string; skip it for backends that would
	// reject an unknown option (e.g. longcat-video). The typed batch above is a
	// proto field every backend simply ignores, so it needs no such gate.
	if UsesLlamaCppServingOptions(cfg.Backend) {
		before := len(cfg.Options)
		cfg.Options = EnsureParallelOptionForModel(cfg.Options, gpu, ctx, cfg.recurrentState)
		if len(cfg.Options) > before {
			xlog.Debug("[hardware_defaults] defaulting parallel slots for concurrent serving",
				"option", cfg.Options[len(cfg.Options)-1], "context", ctx, "vram_gib", gpu.VRAM>>30)
		}
		// A hybrid or recurrent model keeps up to n_ctx_checkpoints copies of its
		// recurrent state per slot in host memory: bound them by a byte budget.
		before = len(cfg.Options)
		slots := slotsFromOptions(cfg.Options)
		cfg.Options = EnsureCheckpointOption(cfg.Options, cfg.recurrentState, slots, hostRAM())
		if len(cfg.Options) > before {
			xlog.Info("[hardware_defaults] bounding context checkpoints of a model with a recurrent state",
				"option", cfg.Options[len(cfg.Options)-1], "state_mib", cfg.recurrentState>>20, "slots", slots)
		}
	}
}

// hostRAM is the container-aware total system memory, 0 when unknown. A
// package var so tests can set it.
var hostRAM = func() uint64 {
	info, err := xsysinfo.GetSystemRAMInfo()
	if err != nil || info == nil {
		return 0
	}
	return info.Total
}

// ParallelSlotsForModel is ParallelSlotsForContext with the recurrent state of
// a hybrid or recurrent model counted too: each slot keeps one state on the
// device, so the slot count halves until the compute headroom check of
// largeContextForDevice holds with the states added.
func ParallelSlotsForModel(g GPU, ctx int, state uint64) int {
	slots := ParallelSlotsForContext(g, ctx)
	if g.VRAM == 0 || state == 0 {
		return slots
	}
	if ctx <= 0 {
		ctx = DefaultContextSize
	}
	extra := uint64(ctx) * uint64(BlackwellPhysicalBatch-DefaultPhysicalBatch) * computeBufferBytesPerCell
	for slots > 1 && extra+uint64(slots)*state > g.VRAM/blackwellBatchHeadroomDivisor {
		slots /= 2
	}
	return slots
}

// EnsureParallelOptionForModel is EnsureParallelOptionForContext for a model
// whose per-slot recurrent state is known (0 for a model without one).
func EnsureParallelOptionForModel(opts []string, gpu GPU, ctx int, state uint64) []string {
	if hasParallelOption(opts) {
		return opts
	}
	if slots := ParallelSlotsForModel(gpu, ctx, state); slots > 1 || gpu.VRAM > 0 {
		return append(opts, fmt.Sprintf("parallel:%d", slots))
	}
	return opts
}

// parseComputeCapability splits a "major.minor" string into integer parts.
// Returns (-1, -1) when it can't be parsed.
func parseComputeCapability(cc string) (int, int) {
	cc = strings.TrimSpace(cc)
	if cc == "" {
		return -1, -1
	}
	majStr, minStr := cc, "0"
	if dot := strings.IndexByte(cc, '.'); dot >= 0 {
		majStr, minStr = cc[:dot], cc[dot+1:]
	}
	maj, err := strconv.Atoi(strings.TrimSpace(majStr))
	if err != nil {
		return -1, -1
	}
	min, err := strconv.Atoi(strings.TrimSpace(minStr))
	if err != nil {
		min = 0
	}
	return maj, min
}
