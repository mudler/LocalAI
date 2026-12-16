package worker

import (
	"cmp"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

var (
	totalAvailableVRAM  = xsysinfo.TotalAvailableVRAM
	hasUnifiedMemory    = xsysinfo.HasUnifiedMemory
	getGPUAggregateInfo = xsysinfo.GetGPUAggregateInfo
	getSystemRAMInfo    = xsysinfo.GetSystemRAMInfo
	getCPUInfo          = xsysinfo.GetCPUInfo
	defaultThreads      = xsysinfo.DefaultThreads
	readGPUTelemetry    = xsysinfo.ReadGPUTelemetry
)

func clampCPUUsage(usage float64) float64 {
	if math.IsNaN(usage) || usage < 0 {
		return 0
	}
	if usage > 100 {
		return 100
	}
	return usage
}

// effectiveBasePort returns the port used as base for gRPC backend processes.
// Priority: Addr port → ServeAddr port → 50051
func (cfg *Config) effectiveBasePort() int {
	for _, addr := range []string{cfg.Addr, cfg.ServeAddr} {
		if addr == "" {
			continue
		}
		_, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			xlog.Warn("Invalid worker address; trying the next base-port source", "addr", addr, "error", err)
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			xlog.Warn("Invalid worker port; trying the next base-port source", "addr", addr, "port", portStr, "error", err)
			continue
		}
		if port > 0 && port <= 65535 {
			return port
		}
		xlog.Warn("Worker port is outside the valid range; trying the next base-port source", "addr", addr, "port", port)
	}
	return 50051
}

// effectiveMaxPort returns the last port the gRPC backend allocator may hand
// out. The range is [basePort, maxPort]; its width is the number of backend
// processes this worker can run concurrently, minus whatever the port
// quarantine is holding at the time.
//
// An unset, non-positive, or out-of-order value falls back to 65535 — the
// historical (unbounded) behaviour clamped to something bindable.
// Misconfiguring this must not shrink the range to nothing and wedge every
// backend start on the worker.
func (cfg *Config) effectiveMaxPort(basePort int) int {
	if cfg.GRPCMaxPort <= 0 {
		return defaultMaxPort
	}
	if cfg.GRPCMaxPort > defaultMaxPort {
		xlog.Warn("Configured gRPC max port is above the highest TCP port; clamping",
			"configured", cfg.GRPCMaxPort, "max", defaultMaxPort)
		return defaultMaxPort
	}
	if cfg.GRPCMaxPort < basePort {
		xlog.Warn("Configured gRPC max port is below the base port; ignoring it and using the full range",
			"configured", cfg.GRPCMaxPort, "basePort", basePort, "max", defaultMaxPort)
		return defaultMaxPort
	}
	return cfg.GRPCMaxPort
}

// advertiseAddr returns the address the frontend should use to reach this node.
func (cfg *Config) advertiseAddr() string {
	if cfg.AdvertiseAddr != "" {
		return cfg.AdvertiseAddr
	}
	if cfg.Addr != "" {
		return cfg.Addr
	}
	hostname, err := os.Hostname()
	if err != nil {
		xlog.Warn("Failed to determine worker hostname; advertising localhost", "error", err)
	}
	return fmt.Sprintf("%s:%d", cmp.Or(hostname, "localhost"), cfg.effectiveBasePort())
}

// hasRoutableAddress reports whether the operator started this worker with an
// address that the frontends can reach (--addr or --advertise-addr). Such a
// worker can be reached by a frontend that dials, and it registers its address.
// A worker without one is reached only through its tunnel.
func (cfg *Config) hasRoutableAddress() bool {
	return cfg.Addr != "" || cfg.AdvertiseAddr != ""
}

// bindHost returns the host that this worker binds its backend processes and its
// file-transfer server to.
//
// A worker that holds no NATS route and has no routable address is reached
// through its tunnel only, and binds loopback. Nothing dials it, and an open port
// that nothing uses is surface. A worker with a routable address binds all
// interfaces, because a frontend can dial it. A worker on NATS binds all
// interfaces whatever its address: the frontends reach its backends by dialling
// the address it registers.
func (cfg *Config) bindHost(holdsNATS bool) string {
	if !holdsNATS && !cfg.hasRoutableAddress() {
		return loopbackHost
	}
	return "0.0.0.0"
}

// resolveHTTPAddr returns the address to bind the HTTP file transfer server to.
// Uses basePort-1 so it doesn't conflict with dynamically allocated gRPC ports
// which grow upward from basePort.
func (cfg *Config) resolveHTTPAddr(bindHost string) string {
	if cfg.HTTPAddr != "" {
		return cfg.HTTPAddr
	}
	return fmt.Sprintf("%s:%d", bindHost, cfg.effectiveBasePort()-1)
}

// advertiseHTTPAddr returns the HTTP address the frontend should use to reach
// this node for file transfer.
func (cfg *Config) advertiseHTTPAddr() string {
	if cfg.AdvertiseHTTPAddr != "" {
		return cfg.AdvertiseHTTPAddr
	}
	advertiseAddr := cfg.advertiseAddr()
	advHost, _, err := net.SplitHostPort(advertiseAddr)
	if err != nil {
		xlog.Warn("Invalid worker advertise address; advertising file transfer on localhost", "addr", advertiseAddr, "error", err)
		advHost = "localhost"
	}
	httpPort := cfg.effectiveBasePort() - 1
	return net.JoinHostPort(advHost, strconv.Itoa(httpPort))
}

// registrationBody builds the JSON body for node registration.
func (cfg *Config) registrationBody() map[string]any {
	nodeName := cfg.nodeName()

	// Detect GPU info for VRAM-aware scheduling
	totalVRAM, err := totalAvailableVRAM()
	if err != nil {
		xlog.Debug("Failed to detect worker VRAM; registering without GPU capacity", "error", err)
	}
	gpuVendor, err := xsysinfo.DetectGPUVendor()
	if err != nil {
		xlog.Debug("Failed to detect worker GPU vendor; registering without vendor metadata", "error", err)
	}
	// Compute capability (e.g. "12.1" for GB10) lets the router pick per-arch
	// options (e.g. larger physical batch on Blackwell). Detected on the worker
	// because only the worker sees the GPU in distributed mode.
	gpuComputeCap := xsysinfo.NVIDIAComputeCapability()
	// Report our own meta-backend capability so the controller can list the
	// backends this cluster can actually run. The controller cannot infer it
	// from the GPU vendor alone: OS-dependent capabilities (metal, darwin-x86,
	// nvidia-l4t) and the CUDA runtime refinements are only observable here.
	capability := ""
	if systemState, err := system.GetSystemState(); err != nil {
		xlog.Warn("Could not detect system capability for node registration", "error", err)
	} else {
		capability = systemState.DetectedCapability()
	}

	maxReplicas := cfg.MaxReplicasPerModel
	if maxReplicas < 1 {
		maxReplicas = 1
	}
	body := map[string]any{
		"name":         nodeName,
		"address":      cfg.advertiseAddr(),
		"http_address": cfg.advertiseHTTPAddr(),
		// Says if the two addresses above can be reached. The frontend drops them
		// when this is false.
		"routable":               cfg.hasRoutableAddress(),
		"total_vram":             totalVRAM,
		"available_vram":         totalVRAM, // initially all VRAM is available
		"gpu_vendor":             gpuVendor,
		"gpu_compute_capability": gpuComputeCap,
		"capability":             capability,
		"max_replicas_per_model": maxReplicas,
		"node_weight":            cfg.NodeWeight,
		"split_server":           cfg.SplitServer, // the admin's choice on the frontend wins
		"version":                internal.Version,
		"commit":                 internal.Commit,
		"reclaim_protocol":       workerctl.ReclaimProtocol,
	}

	// Report free space on the filesystem that backs the MODELS directory.
	// That is where staged weights land, so it is the only mount whose free
	// space decides whether this node can accept a model — the scheduler uses
	// it to avoid picking a node that would fail with ENOSPC mid-transfer.
	if diskInfo, err := xsysinfo.GetDiskInfo(cfg.ModelsPath); err != nil {
		// Omitted, not zeroed: total_disk == 0 is how the frontend recognises
		// "this worker does not report disk" and keeps it in rotation.
		xlog.Warn("Failed to detect worker models-path disk capacity; registering without it",
			"path", cfg.ModelsPath, "error", err)
	} else {
		body["total_disk"] = diskInfo.Total
		body["available_disk"] = diskInfo.Available
	}

	// Report the operator-set budget as a STRING so the server resolves and
	// enforces it against the raw VRAM above. The worker never caps its own
	// total_vram/available_vram, and never touches the xsysinfo process-global
	// budget (that is standalone-only). Omit when unset.
	if cfg.VRAMBudget != "" {
		body["vram_budget"] = cfg.VRAMBudget
	}
	cfg.addMemoryLimits(body)
	if hasUnifiedMemory() {
		body["unified_memory"] = true
	}

	// Report system RAM independently from VRAM so both discrete-GPU and
	// unified-memory workers expose the capacity visible to the host.
	ramInfo, err := getSystemRAMInfo()
	if err != nil {
		xlog.Debug("Failed to detect worker RAM for registration", "error", err)
	} else {
		body["total_ram"] = ramInfo.Total
		body["available_ram"] = ramInfo.Available
	}
	// The registration client adds the registration token and the join token.

	// The thread count this worker would use for a model that sets none. The
	// frontend has its own CPU, so it cannot know this one.
	body["default_threads"] = defaultThreads()

	if cpuInfo, err := getCPUInfo(); err != nil {
		xlog.Debug("Failed to sample worker CPU for registration", "error", err)
	} else {
		body["cpu_logical_cores"] = cpuInfo.LogicalCores
		body["cpu_usage_percent"] = clampCPUUsage(cpuInfo.UsagePercent)
		body["cpu_load_1"] = cpuInfo.Load1
	}

	// Parse and add static node labels. Always include the auto-label
	// `node.replica-slots=N` so AND-selectors in ModelSchedulingConfig can
	// target high-capacity nodes (e.g. {"node.replica-slots":"4"}).
	labels := make(map[string]string)
	if cfg.NodeLabels != "" {
		for _, pair := range strings.Split(cfg.NodeLabels, ",") {
			pair = strings.TrimSpace(pair)
			if k, v, ok := strings.Cut(pair, "="); ok {
				labels[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	labels["node.replica-slots"] = strconv.Itoa(maxReplicas)
	body["labels"] = labels

	return body
}

// heartbeatBody returns the current VRAM/RAM stats for heartbeat payloads.
//
// When aggregate VRAM usage is unknown (no GPU, a temporary detection
// failure, or a GPU whose memory in use the OS does not report), we deliberately OMIT available_vram so the frontend keeps its
// last good value — overwriting with 0 makes the UI show the node as "fully
// used", while reporting total-as-available lies to the scheduler about
// free capacity.
func (cfg *Config) heartbeatBody() map[string]any {
	// The incarnation lets the controller learn that this worker restarted, and
	// so that every load operation of the previous process ended.
	body := map[string]any{"worker_incarnation": workerIncarnation, "reclaim_protocol": workerctl.ReclaimProtocol}
	aggregate := getGPUAggregateInfo()
	if aggregate.TotalVRAM > 0 && !aggregate.UsageUnknown {
		body["available_vram"] = aggregate.FreeVRAM
	}

	// RAM availability changes independently from VRAM on discrete-GPU nodes.
	ramInfo, err := getSystemRAMInfo()
	if err != nil {
		xlog.Debug("Failed to detect worker RAM for heartbeat", "error", err)
	} else {
		body["available_ram"] = ramInfo.Available
	}

	// Free disk changes far faster than VRAM under staging traffic (each
	// accepted model permanently consumes space), so it has to be refreshed
	// every heartbeat rather than only at registration — a node that filled up
	// hours after registering is precisely the case that broke.
	if diskInfo, err := xsysinfo.GetDiskInfo(cfg.ModelsPath); err != nil {
		xlog.Debug("Failed to detect worker models-path disk capacity for heartbeat",
			"path", cfg.ModelsPath, "error", err)
	} else {
		body["total_disk"] = diskInfo.Total
		body["available_disk"] = diskInfo.Available
	}

	if cpuInfo, err := getCPUInfo(); err != nil {
		xlog.Debug("Failed to sample worker CPU for heartbeat", "error", err)
	} else {
		body["cpu_usage_percent"] = clampCPUUsage(cpuInfo.UsagePercent)
		body["cpu_load_1"] = cpuInfo.Load1
	}

	// GPU utilisation, power draw and temperature, when the platform gives
	// them. Each one that is unknown is left out, never sent as zero. The power
	// is the reading of the GPU itself, not an estimate of the whole machine.
	readGPUTelemetry().AddTo(body)
	return body
}

// addMemoryLimits reports the memory settings the worker's env sets. A value
// that does not parse is left out with a warning: the cluster value applies.
func (cfg *Config) addMemoryLimits(body map[string]any) {
	if v := strings.TrimSpace(cfg.MaxActiveBackends); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			body["max_active_backends"] = n
		} else {
			xlog.Warn("Ignoring LOCALAI_MAX_ACTIVE_BACKENDS: not a whole number of 0 or more", "value", v)
		}
	}
	if v := strings.TrimSpace(cfg.ModelSwap); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			body["model_swap"] = b
		} else {
			xlog.Warn("Ignoring LOCALAI_MODEL_SWAP: not true or false", "value", v)
		}
	}
	if v := strings.ToLower(strings.TrimSpace(cfg.DistributedMemoryEviction)); v != "" && v != "inherit" {
		switch v {
		case "allow", "true", "on", "1":
			body["distributed_memory_eviction"] = "allow"
		case "never", "false", "off", "0":
			body["distributed_memory_eviction"] = "never"
		default:
			xlog.Warn("Ignoring LOCALAI_DISTRIBUTED_MEMORY_EVICTION: not allow, never or inherit", "value", v)
		}
	}
	if v := strings.TrimSpace(cfg.MemoryReclaimerThreshold); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			body["memory_reclaimer_threshold"] = f
		} else {
			xlog.Warn("Ignoring LOCALAI_MEMORY_RECLAIMER_THRESHOLD: not a number in (0, 1]", "value", v)
		}
	}
}
