package xsysinfo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jaypipes/ghw"
	"github.com/jaypipes/ghw/pkg/gpu"
	"github.com/mudler/LocalAI/pkg/vrambudget"
	"github.com/mudler/xlog"
)

// defaultVRAMBudget is the process-wide allocation cap set by standalone
// local-ai (LOCALAI_VRAM_BUDGET / the Settings page). nil pointer = no cap.
// The aggregate getters below apply it before returning so every allocation
// decision (hardware defaults, context-fit, watchdog) inherits the cap without
// per-call-site changes. Distributed workers deliberately leave this unset and
// report raw VRAM; the server applies per-node budgets instead.
var defaultVRAMBudget atomic.Pointer[vrambudget.Budget]

// SetDefaultVRAMBudget installs the process-wide VRAM allocation cap. Safe to
// call at startup and again live when the Settings page changes it.
func SetDefaultVRAMBudget(b vrambudget.Budget) {
	bb := b
	defaultVRAMBudget.Store(&bb)
}

// DefaultVRAMBudget returns the current process-wide cap (unset Budget = none).
func DefaultVRAMBudget() vrambudget.Budget {
	if p := defaultVRAMBudget.Load(); p != nil {
		return *p
	}
	return vrambudget.Budget{}
}

// GPU vendor constants
const (
	VendorNVIDIA  = "nvidia"
	VendorAMD     = "amd"
	VendorIntel   = "intel"
	VendorApple   = "apple"
	VendorVulkan  = "vulkan"
	VendorUnknown = "unknown"
)

// UnifiedMemoryDevices is a list of GPU device name patterns that use unified memory
// (shared with system RAM). When these devices are detected and report N/A for VRAM,
// we fall back to system RAM information.
var UnifiedMemoryDevices = []string{
	"NVIDIA GB10",
	"GB10",
	"NVIDIA Thor",
	"Thor",
}

// GPUMemoryInfo contains real-time GPU memory usage information
type GPUMemoryInfo struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
	// BDF is the canonical PCI bus address (dddd:bb:dd.f) when known.
	// Populated by detection paths that can attribute the device to a
	// PCI location (clinfo, future amdgpu/nvidia paths); empty for
	// non-PCI devices (Apple, integrated SoCs) or detection paths
	// that don't surface it (nvidia-smi --query-gpu doesn't include
	// pci.bus_id by default).
	BDF          string  `json:"bdf,omitempty"`
	TotalVRAM    uint64  `json:"total_vram"`    // Total VRAM in bytes
	UsedVRAM     uint64  `json:"used_vram"`     // Used VRAM in bytes
	FreeVRAM     uint64  `json:"free_vram"`     // Free VRAM in bytes
	UsagePercent float64 `json:"usage_percent"` // Usage as percentage (0-100)
	// UsageUnknown is set when the total is known but the memory in use is
	// not, for example on Windows without the GPU memory performance
	// counters. UsedVRAM, FreeVRAM and UsagePercent are then 0 and mean
	// "unknown", not "empty" or "full".
	UsageUnknown bool `json:"usage_unknown,omitempty"`
	// SharedMemory is set when the device is an integrated GPU whose memory
	// is drawn from the system memory, as read from its driver (an AMD APU
	// whose GTT pool dwarfs its carve-out). Name-based detection is in
	// ClassifyMemory.
	SharedMemory bool `json:"shared_memory,omitempty"`
}

// GPUAggregateInfo contains aggregate GPU information across all GPUs
type GPUAggregateInfo struct {
	TotalVRAM    uint64  `json:"total_vram"`
	UsedVRAM     uint64  `json:"used_vram"`
	FreeVRAM     uint64  `json:"free_vram"`
	UsagePercent float64 `json:"usage_percent"`
	GPUCount     int     `json:"gpu_count"`
	// UsageUnknown is set when the usage of at least one GPU is unknown (see
	// GPUMemoryInfo.UsageUnknown). UsedVRAM, FreeVRAM and UsagePercent are
	// then 0, and a worker does not report its free VRAM.
	UsageUnknown bool `json:"usage_unknown,omitempty"`
}

// AggregateMemoryInfo contains aggregate memory information (unified for GPU/RAM)
type AggregateMemoryInfo struct {
	TotalMemory  uint64  `json:"total_memory"`
	UsedMemory   uint64  `json:"used_memory"`
	FreeMemory   uint64  `json:"free_memory"`
	UsagePercent float64 `json:"usage_percent"`
	GPUCount     int     `json:"gpu_count"`
	// UsageUnknown: see GPUAggregateInfo.UsageUnknown.
	UsageUnknown bool `json:"usage_unknown,omitempty"`
}

// ResourceInfo represents unified memory resource information
type ResourceInfo struct {
	Type      string              `json:"type"` // "gpu" or "ram"
	Available bool                `json:"available"`
	GPUs      []GPUMemoryInfo     `json:"gpus,omitempty"`
	RAM       *SystemRAMInfo      `json:"ram,omitempty"`
	Aggregate AggregateMemoryInfo `json:"aggregate"`
}

var gpusOnce = sync.OnceValues(func() ([]*gpu.GraphicsCard, error) {
	gpu, err := ghw.GPU()
	if err != nil {
		return nil, err
	}
	return gpu.GraphicsCards, nil
})

func GPUs() ([]*gpu.GraphicsCard, error) {
	return gpusOnce()
}

func TotalAvailableVRAM() (uint64, error) {
	if total := VRAMTotalOverride(); total > 0 {
		capped, _ := DefaultVRAMBudget().Apply(total, total)
		return capped, nil
	}
	gpus, _ := GPUs()
	if total := totalVRAM(GetGPUMemoryUsage(), gpus); total > 0 {
		capped, _ := DefaultVRAMBudget().Apply(total, total)
		return capped, nil
	}
	return 0, nil
}

// totalVRAM prefers binary detection (nvidia-smi/rocm-smi report true
// per-card VRAM) over ghw, whose per-card memory is the system RAM of the
// card's NUMA node -- the same order as MinPerGPUVRAM. ghw remains the
// fallback for images without the vendor tools, except for cards that
// cannot share system memory (see ghwCardMemory).
func totalVRAM(infos []GPUMemoryInfo, cards []*gpu.GraphicsCard) uint64 {
	var total uint64
	for _, info := range plausibleDevices(infos) {
		total += info.TotalVRAM
	}
	if total > 0 {
		return total
	}
	for _, mem := range ghwCardMemory(cards) {
		total += mem
	}
	return total
}

// MinPerGPUVRAM returns the total VRAM of the SMALLEST GPU on the host (in
// bytes), or 0 when no per-device VRAM is known. Unlike TotalAvailableVRAM
// (which sums across devices) this reports a single device's ceiling, which is
// the right figure for decisions about what must fit on one card: the compute
// buffer (sized by n_ubatch) and the parallel-slot tier. Summing a multi-GPU
// host's VRAM over-provisions those into a per-device OOM (issue #10485).
//
// Unified-memory devices (GB10, Apple) report system RAM as their single
// device's VRAM, so they are unaffected.
func MinPerGPUVRAM() (uint64, error) {
	v := MinPerGPUTotalVRAM()
	if v == 0 {
		return 0, nil
	}
	capped, _ := DefaultVRAMBudget().Apply(v, v)
	return capped, nil
}

// MinPerGPUTotalVRAM is MinPerGPUVRAM before the VRAM budget: the physical
// VRAM of the smallest GPU, which does not change while the process runs.
// With LOCALAI_VRAM_TOTAL set, it is that total split over the GPUs.
func MinPerGPUTotalVRAM() uint64 {
	infos := plausibleDevices(GetGPUMemoryUsage())
	if total := VRAMTotalOverride(); total > 0 {
		cards, _ := GPUs()
		return perGPUOverride(total, infos, gpuCountForOverride(infos, cards))
	}

	// Prefer per-device binary detection (nvidia-smi/rocm-smi report true
	// per-card VRAM); ghw's per-card memory is NUMA node RAM.
	if v := minNonZeroVRAM(infos); v > 0 {
		return v
	}

	// Fallback: ghw per-card memory, taking the minimum non-zero card.
	if gpus, err := GPUs(); err == nil {
		return minGHWCardMemory(gpus)
	}

	return 0
}

// minNonZeroVRAM returns the smallest non-zero TotalVRAM across the given GPUs,
// or 0 when none report VRAM.
func minNonZeroVRAM(infos []GPUMemoryInfo) uint64 {
	var min uint64
	for _, g := range infos {
		if g.TotalVRAM == 0 {
			continue
		}
		if min == 0 || g.TotalVRAM < min {
			min = g.TotalVRAM
		}
	}
	return min
}

// HasGPU reports whether a GPU of the given vendor is present. An empty
// vendor asks whether the host has any GPU at all.
//
// Both legs consult sysfs as well as ghw: ghw enumeration fails outright
// on images with no pci.ids database, and returning "no GPU" there is
// what made a passed-through Intel Arc invisible in #10941.
func HasGPU(vendor string) bool {
	if vendor == "" {
		gpus, err := GPUs()
		if err == nil && len(gpus) > 0 {
			return true
		}
		return len(scanSysfsGPUs(defaultSysfsDRMPath)) > 0 || len(platformGPUMemory()) > 0
	}
	return hasGPUVendor(vendor)
}

// DetectGPUVendor detects the GPU vendor using multiple methods with fallbacks.
// First tries ghw library, then falls back to binary detection.
// Returns vendor string (VendorNVIDIA, VendorAMD, VendorIntel, VendorVulkan) or empty string if not detected.
// Priority order: NVIDIA > AMD > Intel > Vulkan
func DetectGPUVendor() (string, error) {
	// First, try ghw library detection
	if vendor := vendorFromGHW(ghwCards()); vendor != "" {
		xlog.Debug("GPU vendor detected via ghw", "vendor", vendor)
		return vendor, nil
	}

	// Then read PCI vendor IDs straight from sysfs. ghw needs a pci.ids
	// database file to resolve vendor names and errors out entirely when
	// the image doesn't ship one, which is how a passed-through Intel Arc
	// ended up undetected in #10941.
	if vendor := sysfsVendorPriority(defaultSysfsDRMPath); vendor != "" {
		xlog.Debug("GPU vendor detected via sysfs", "vendor", vendor)
		return vendor, nil
	}

	// The adapters the OS reports (DXGI on Windows, nothing elsewhere).
	if vendor := vendorFromAdapterInfos(platformGPUMemory()); vendor != "" {
		xlog.Debug("GPU vendor detected via the OS adapter list", "vendor", vendor)
		return vendor, nil
	}

	// Fallback to binary detection (priority: NVIDIA > AMD > Intel > Vulkan)
	// Check for nvidia-smi
	if _, err := exec.LookPath("nvidia-smi"); err == nil {
		xlog.Debug("GPU vendor detected via binary", "vendor", VendorNVIDIA, "binary", "nvidia-smi")
		return VendorNVIDIA, nil
	}

	// Check for rocm-smi (AMD)
	if _, err := exec.LookPath("rocm-smi"); err == nil {
		xlog.Debug("GPU vendor detected via binary", "vendor", VendorAMD, "binary", "rocm-smi")
		return VendorAMD, nil
	}

	// Check for xpu-smi or intel_gpu_top (Intel)
	if _, err := exec.LookPath("xpu-smi"); err == nil {
		xlog.Debug("GPU vendor detected via binary", "vendor", VendorIntel, "binary", "xpu-smi")
		return VendorIntel, nil
	}
	if _, err := exec.LookPath("intel_gpu_top"); err == nil {
		xlog.Debug("GPU vendor detected via binary", "vendor", VendorIntel, "binary", "intel_gpu_top")
		return VendorIntel, nil
	}

	// Check for NVIDIA integrated GPU (Tegra / DGX Spark / Thor) —
	// nvidia-smi may be absent or unreliable on these unified-memory SoCs.
	if isNVIDIAIntegratedGPU() {
		xlog.Debug("GPU vendor detected via NVIDIA SoC", "vendor", VendorNVIDIA)
		return VendorNVIDIA, nil
	}

	// Check for vulkaninfo (Vulkan - lowest priority as it can detect any GPU)
	if _, err := exec.LookPath("vulkaninfo"); err == nil {
		xlog.Debug("GPU vendor detected via binary", "vendor", VendorVulkan, "binary", "vulkaninfo")
		return VendorVulkan, nil
	}

	// Check for Apple Silicon (macOS)
	if appleGPUs := getAppleGPUMemory(); len(appleGPUs) > 0 {
		xlog.Debug("GPU vendor detected via system_profiler", "vendor", VendorApple)
		return VendorApple, nil
	}

	// No vendor detected
	return "", nil
}

// HasUnifiedMemory reports whether a GPU of this host shares the system
// memory (a GB10, a Thor, or Apple silicon). On such a host the GPU and the
// system draw from one pool, so filling it starves the host too.
func HasUnifiedMemory() bool {
	for _, g := range GetGPUMemoryUsage() {
		if g.Vendor == VendorApple || isUnifiedMemoryDevice(g.Name) {
			return true
		}
	}
	return false
}

// isUnifiedMemoryDevice checks if the given GPU name matches any known unified memory device
func isUnifiedMemoryDevice(gpuName string) bool {
	gpuNameUpper := strings.ToUpper(gpuName)
	for _, pattern := range UnifiedMemoryDevices {
		if strings.Contains(gpuNameUpper, strings.ToUpper(pattern)) {
			return true
		}
	}
	return false
}

// GetGPUMemoryUsage returns real-time GPU memory usage for all detected GPUs.
// It tries multiple vendor-specific tools in order: NVIDIA, AMD, Intel, Vulkan.
// Returns an empty slice if no GPU monitoring tools are available.
func GetGPUMemoryUsage() []GPUMemoryInfo {
	var gpus []GPUMemoryInfo

	// Try NVIDIA first
	nvidiaGPUs := getNVIDIAGPUMemory()
	if len(nvidiaGPUs) > 0 {
		gpus = append(gpus, nvidiaGPUs...)
	}

	// GPUs the OS reports itself (DXGI on Windows, where the Linux vendor
	// tools and sysfs do not exist). nvidia-smi entries win over these.
	gpus = mergeOSAdapters(gpus, platformGPUMemory())

	// XXX: Note - I could not test this with AMD and Intel GPUs, so I'm not sure if it works and it was added with the help of AI.

	// Try AMD ROCm
	var amdGPUs []GPUMemoryInfo
	if !gpuListHasVendor(gpus, VendorAMD) {
		amdGPUs = getAMDGPUMemory()
	}
	if len(amdGPUs) > 0 {
		// Adjust indices to continue from NVIDIA GPUs
		startIdx := len(gpus)
		for i := range amdGPUs {
			amdGPUs[i].Index = startIdx + i
		}
		gpus = append(gpus, amdGPUs...)
	}

	// Try Intel
	var intelGPUs []GPUMemoryInfo
	if !gpuListHasVendor(gpus, VendorIntel) {
		intelGPUs = getIntelGPUMemory()
	}
	if len(intelGPUs) > 0 {
		startIdx := len(gpus)
		for i := range intelGPUs {
			intelGPUs[i].Index = startIdx + i
		}
		gpus = append(gpus, intelGPUs...)
	}

	// Try NVIDIA integrated GPUs (Tegra Jetson, DGX Spark, Thor — unified memory).
	// These either lack nvidia-smi or have it behave unreliably, so we detect
	// them via SoC sysfs and report system RAM figures.
	if len(gpus) == 0 {
		integratedGPUs := getNVIDIAIntegratedGPUMemory()
		gpus = append(gpus, integratedGPUs...)
	}

	// Try Vulkan as fallback for device detection (limited real-time data)
	if len(gpus) == 0 {
		vulkanGPUs := getVulkanGPUMemory()
		gpus = append(gpus, vulkanGPUs...)
	}

	// Try Apple Silicon (macOS only)
	if len(gpus) == 0 {
		appleGPUs := getAppleGPUMemory()
		gpus = append(gpus, appleGPUs...)
	}

	return gpus
}

// GetGPUAggregateInfo returns aggregate GPU information across all GPUs
func GetGPUAggregateInfo() GPUAggregateInfo {
	return aggregateGPUInfo(GetGPUMemoryUsage(), VRAMTotalOverride(), DefaultVRAMBudget())
}

// aggregateGPUInfo sums the GPUs, replaces the total with totalOverride when
// it is set (LOCALAI_VRAM_TOTAL), and then applies the VRAM budget b.
func aggregateGPUInfo(gpus []GPUMemoryInfo, totalOverride uint64, b vrambudget.Budget) GPUAggregateInfo {
	var aggregate GPUAggregateInfo
	gpus = plausibleDevices(gpus)
	gpus = preferDiscrete(gpus)
	aggregate.GPUCount = len(gpus)

	for _, gpu := range gpus {
		aggregate.TotalVRAM += gpu.TotalVRAM
		aggregate.UsedVRAM += gpu.UsedVRAM
		aggregate.FreeVRAM += gpu.FreeVRAM
		if gpu.UsageUnknown {
			aggregate.UsageUnknown = true
		}
	}

	if aggregate.TotalVRAM > 0 {
		aggregate.UsagePercent = float64(aggregate.UsedVRAM) / float64(aggregate.TotalVRAM) * 100
	}

	// The operator's total wins over detection; the budget below is a share
	// of it.
	aggregate = applyVRAMTotalOverride(aggregate, totalOverride)

	// Apply the process-wide allocation cap so scheduling/hardware-default
	// consumers see budgeted capacity, not physical capacity.
	if b.IsSet() && aggregate.TotalVRAM > 0 {
		aggregate.TotalVRAM, aggregate.FreeVRAM = b.Apply(aggregate.TotalVRAM, aggregate.FreeVRAM)
		aggregate.UsedVRAM = aggregate.TotalVRAM - aggregate.FreeVRAM
		if aggregate.TotalVRAM > 0 {
			aggregate.UsagePercent = float64(aggregate.UsedVRAM) / float64(aggregate.TotalVRAM) * 100
		}
	}

	// A partial sum is not a usage. Without this, the budget step above would
	// read a free of 0 as "all used", and the memory reclaimer would act on it.
	if aggregate.UsageUnknown {
		aggregate.UsedVRAM, aggregate.FreeVRAM, aggregate.UsagePercent = 0, 0, 0
	}

	return aggregate
}

// preferDiscrete drops shared-memory (APU / integrated GPU) entries when the
// host also reports a discrete GPU.
//
// A shared-memory GPU's figure is VRAM plus the GTT aperture the kernel lets
// it borrow from system RAM (see amdSharedMemoryAPU), which is right when the
// APU is the only accelerator: that is all the machine can offer. Adding it to
// a discrete card's VRAM double-counts the same system RAM and inflates the
// capacity the scheduler sees -- an RTX 5050 host with a Ryzen iGPU advertised
// ~55GiB and the scheduler placed models far larger than the 8GB card can
// hold, which then ran CPU-only. With a discrete GPU present, that card is the
// accelerator to schedule on; the APU entry is kept only when nothing else is.
func preferDiscrete(infos []GPUMemoryInfo) []GPUMemoryInfo {
	hasDiscrete := false
	for _, info := range infos {
		if !info.SharedMemory {
			hasDiscrete = true
			break
		}
	}
	if !hasDiscrete {
		return infos
	}
	out := make([]GPUMemoryInfo, 0, len(infos))
	for _, info := range infos {
		if info.SharedMemory {
			continue
		}
		out = append(out, info)
	}
	return out
}

var (
	computeCapOnce   sync.Once
	computeCapResult string
)

// NVIDIAComputeCapability returns the highest NVIDIA GPU compute capability on
// this host as a "major.minor" string (e.g. "12.1" for GB10 / DGX Spark), or ""
// when nvidia-smi is unavailable or reports none. Detected once and cached.
//
// This runs where the GPU actually is. In distributed mode it is reported by
// each worker on registration so the router can make per-node decisions rather
// than guessing from the (possibly GPU-less) frontend host.
func NVIDIAComputeCapability() string {
	computeCapOnce.Do(func() {
		computeCapResult = detectNVIDIAComputeCapability()
	})
	return computeCapResult
}

func detectNVIDIAComputeCapability() string {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return ""
	}

	cmd := exec.Command("nvidia-smi", "--query-gpu=compute_cap", "--format=csv,noheader")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("nvidia-smi compute_cap query failed", "error", err, "stderr", stderr.String())
		return ""
	}

	best := ""
	bestMajor, bestMinor := -1, -1
	for line := range strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		maj, min := parseComputeCap(line)
		if maj < 0 {
			continue
		}
		if maj > bestMajor || (maj == bestMajor && min > bestMinor) {
			bestMajor, bestMinor, best = maj, min, line
		}
	}
	if best != "" {
		xlog.Debug("NVIDIA compute capability detected", "compute_cap", best)
	}
	return best
}

// parseComputeCap splits a "major.minor" compute-capability string into its
// integer parts. Returns (-1, -1) if it can't be parsed.
func parseComputeCap(cc string) (int, int) {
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

// getNVIDIAGPUMemory queries NVIDIA GPUs using nvidia-smi
func getNVIDIAGPUMemory() []GPUMemoryInfo {
	// Check if nvidia-smi is available
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil
	}

	cmd := exec.Command("nvidia-smi",
		"--query-gpu=index,name,memory.total,memory.used,memory.free",
		"--format=csv,noheader,nounits")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("nvidia-smi failed", "error", err, "stderr", stderr.String())
		return nil
	}

	var gpus []GPUMemoryInfo
	lines := strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n")

	for line := range lines {
		if line == "" {
			continue
		}

		parts := strings.Split(line, ", ")
		if len(parts) < 5 {
			continue
		}

		idx, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
		name := strings.TrimSpace(parts[1])
		totalStr := strings.TrimSpace(parts[2])
		usedStr := strings.TrimSpace(parts[3])
		freeStr := strings.TrimSpace(parts[4])

		var totalBytes, usedBytes, freeBytes uint64
		var usagePercent float64

		// Check if memory values are N/A (unified memory devices like GB10)
		isNA := totalStr == "[N/A]" || usedStr == "[N/A]" || freeStr == "[N/A]"

		if isNA && isUnifiedMemoryDevice(name) {
			// Unified memory device - fall back to system RAM
			sysInfo, err := GetSystemRAMInfo()
			if err != nil {
				xlog.Debug("failed to get system RAM for unified memory device", "error", err, "device", name)
				// Still add the GPU but with zero memory info
				gpus = append(gpus, GPUMemoryInfo{
					Index:        idx,
					Name:         name,
					Vendor:       VendorNVIDIA,
					TotalVRAM:    0,
					UsedVRAM:     0,
					FreeVRAM:     0,
					UsagePercent: 0,
				})
				continue
			}

			totalBytes = sysInfo.Total
			usedBytes = sysInfo.Used
			freeBytes = sysInfo.Free
			if totalBytes > 0 {
				usagePercent = float64(usedBytes) / float64(totalBytes) * 100
			}
		} else if isNA {
			// Check if this is an NVIDIA integrated / unified-memory SoC — if so,
			// fall back to system RAM (covers Jetson, DGX Spark/GB10, Thor).
			if isNVIDIAIntegratedGPU() {
				xlog.Debug("nvidia-smi returned N/A on NVIDIA integrated GPU, using system RAM", "device", name)
				sysInfo, err := GetSystemRAMInfo()
				if err != nil {
					xlog.Debug("failed to get system RAM for NVIDIA integrated GPU", "error", err, "device", name)
					gpus = append(gpus, GPUMemoryInfo{
						Index:        idx,
						Name:         name,
						Vendor:       VendorNVIDIA,
						TotalVRAM:    0,
						UsedVRAM:     0,
						FreeVRAM:     0,
						UsagePercent: 0,
					})
					continue
				}

				totalBytes = sysInfo.Total
				usedBytes = sysInfo.Used
				freeBytes = sysInfo.Free
				if totalBytes > 0 {
					usagePercent = float64(usedBytes) / float64(totalBytes) * 100
				}
			} else {
				// Truly unknown device with N/A values - skip memory info
				xlog.Debug("nvidia-smi returned N/A for unknown device", "device", name)
				gpus = append(gpus, GPUMemoryInfo{
					Index:        idx,
					Name:         name,
					Vendor:       VendorNVIDIA,
					TotalVRAM:    0,
					UsedVRAM:     0,
					FreeVRAM:     0,
					UsagePercent: 0,
				})
				continue
			}
		} else {
			// Normal GPU with dedicated VRAM
			totalMB, _ := strconv.ParseFloat(totalStr, 64)
			usedMB, _ := strconv.ParseFloat(usedStr, 64)
			freeMB, _ := strconv.ParseFloat(freeStr, 64)

			// Convert MB to bytes
			totalBytes = uint64(totalMB * 1024 * 1024)
			usedBytes = uint64(usedMB * 1024 * 1024)
			freeBytes = uint64(freeMB * 1024 * 1024)

			if totalBytes > 0 {
				usagePercent = float64(usedBytes) / float64(totalBytes) * 100
			}
		}

		gpus = append(gpus, GPUMemoryInfo{
			Index:        idx,
			Name:         name,
			Vendor:       VendorNVIDIA,
			TotalVRAM:    totalBytes,
			UsedVRAM:     usedBytes,
			FreeVRAM:     freeBytes,
			UsagePercent: usagePercent,
		})
	}

	return gpus
}

// getAMDGPUMemory queries AMD GPUs using rocm-smi, falling back to the
// amdgpu sysfs attributes when rocm-smi is absent (ROCm 7+ images ship
// only amd-smi) or reports nothing.
func getAMDGPUMemory() []GPUMemoryInfo {
	if gpus := getAMDRocmSMIMemory(); len(gpus) > 0 {
		return gpus
	}
	return readAMDSysfsGPUMemory(defaultSysfsDRMPath)
}

// getAMDRocmSMIMemory prefers --showmeminfo all so APU GTT pools are
// visible (#12058); falls back to vram-only on older rocm-smi builds that
// reject "all".
func getAMDRocmSMIMemory() []GPUMemoryInfo {
	if _, err := exec.LookPath("rocm-smi"); err != nil {
		return nil
	}

	out, err := runRocmSMIMemInfo("all")
	if err != nil {
		xlog.Debug("rocm-smi --showmeminfo all failed, falling back to vram", "error", err)
		out, err = runRocmSMIMemInfo("vram")
		if err != nil {
			xlog.Debug("rocm-smi failed", "error", err)
			return nil
		}
	}

	return parseRocmSMIMemInfoCSV(out)
}

func runRocmSMIMemInfo(kind string) (string, error) {
	cmd := exec.Command("rocm-smi", "--showmeminfo", kind, "--csv")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// amdSharedMemoryAPU reports whether VRAM/GTT sizes look like an AMD
// integrated GPU with a small UMA carve-out and a large GTT pool.
// Dedicated dGPUs expose a host GTT aperture that must not be treated as
// extra dedicated VRAM (see #12058 / maint guidance).
func amdSharedMemoryAPU(vramTotal, gttTotal uint64) bool {
	if vramTotal == 0 || gttTotal == 0 {
		return false
	}
	// APU UMA defaults (e.g. 512 MiB) sit next to a GTT pool an order of
	// magnitude larger. Discrete cards typically keep GTT within a small
	// multiple of VRAM.
	return gttTotal >= vramTotal*8
}

func scaleRocmMemIfMB(total, used uint64) (uint64, uint64) {
	// Older rocm-smi builds reported MB; treat tiny totals as MB→bytes.
	if total > 0 && total < 1000000 {
		return total * 1024 * 1024, used * 1024 * 1024
	}
	return total, used
}

func parseAMDDeviceIndex(device string) int {
	device = strings.TrimSpace(device)
	if strings.HasPrefix(device, "GPU[") {
		device = strings.TrimPrefix(device, "GPU[")
		device = strings.TrimSuffix(device, "]")
		idx, _ := strconv.Atoi(device)
		return idx
	}
	if after, ok := strings.CutPrefix(device, "card"); ok {
		idx, err := strconv.Atoi(after)
		if err == nil {
			return idx
		}
	}
	return 0
}

// parseRocmSMIMemInfoCSV parses rocm-smi --showmeminfo {vram|all} --csv.
// When the CSV includes GTT columns and the VRAM/GTT ratio matches an AMD
// shared-memory APU, GTT is folded into Total/Used so detection reflects
// usable HIP memory instead of the BIOS UMA carve-out alone (#12058).
func parseRocmSMIMemInfoCSV(output string) []GPUMemoryInfo {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 0 {
		return nil
	}

	header := strings.Split(lines[0], ",")
	vramTotalIdx, vramUsedIdx, gttTotalIdx, gttUsedIdx := -1, -1, -1, -1
	for i, col := range header {
		key := strings.ToLower(strings.TrimSpace(col))
		switch {
		case strings.Contains(key, "vis_vram"):
			// Ignore visible VRAM columns; they duplicate the UMA carve-out.
			continue
		case strings.Contains(key, "gtt") && strings.Contains(key, "used"):
			gttUsedIdx = i
		case strings.Contains(key, "gtt") && strings.Contains(key, "total"):
			gttTotalIdx = i
		case strings.Contains(key, "vram") && strings.Contains(key, "used"):
			vramUsedIdx = i
		case strings.Contains(key, "vram") && strings.Contains(key, "total"):
			vramTotalIdx = i
		}
	}

	// Legacy / headerless fallback: device,total,used positional layout.
	headerAware := vramTotalIdx >= 0 && vramUsedIdx >= 0
	if !headerAware {
		vramTotalIdx, vramUsedIdx = 1, 2
	}

	var gpus []GPUMemoryInfo
	start := 0
	if headerAware || looksLikeRocmMemInfoHeader(lines[0]) {
		start = 1
	}

	for _, line := range lines[start:] {
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		need := vramUsedIdx
		if gttUsedIdx > need {
			need = gttUsedIdx
		}
		if gttTotalIdx > need {
			need = gttTotalIdx
		}
		if vramTotalIdx > need {
			need = vramTotalIdx
		}
		if len(parts) <= need || len(parts) < 3 {
			continue
		}

		vramTotal, _ := strconv.ParseUint(strings.TrimSpace(parts[vramTotalIdx]), 10, 64)
		vramUsed, _ := strconv.ParseUint(strings.TrimSpace(parts[vramUsedIdx]), 10, 64)
		vramTotal, vramUsed = scaleRocmMemIfMB(vramTotal, vramUsed)

		var gttTotal, gttUsed uint64
		if headerAware && gttTotalIdx >= 0 && gttTotalIdx < len(parts) {
			gttTotal, _ = strconv.ParseUint(strings.TrimSpace(parts[gttTotalIdx]), 10, 64)
			if gttUsedIdx >= 0 && gttUsedIdx < len(parts) {
				gttUsed, _ = strconv.ParseUint(strings.TrimSpace(parts[gttUsedIdx]), 10, 64)
			}
			gttTotal, gttUsed = scaleRocmMemIfMB(gttTotal, gttUsed)
		}

		gpus = append(gpus, amdGPUMemoryInfo(parseAMDDeviceIndex(parts[0]), amdDefaultName,
			vramTotal, vramUsed, gttTotal, gttUsed))
	}

	return gpus
}

// amdGPUMemoryInfo builds the report for one AMD GPU, folding GTT into
// the totals when the sizes match a shared-memory APU (#12058).
func amdGPUMemoryInfo(index int, name string, vramTotal, vramUsed, gttTotal, gttUsed uint64) GPUMemoryInfo {
	totalBytes, usedBytes := vramTotal, vramUsed
	shared := amdSharedMemoryAPU(vramTotal, gttTotal)
	if shared {
		totalBytes = vramTotal + gttTotal
		usedBytes = vramUsed + gttUsed
		xlog.Debug("AMD shared-memory APU detected; folding GTT into VRAM totals",
			"vram_total", vramTotal, "gtt_total", gttTotal, "combined_total", totalBytes)
	}

	freeBytes := uint64(0)
	if totalBytes > usedBytes {
		freeBytes = totalBytes - usedBytes
	}

	usagePercent := 0.0
	if totalBytes > 0 {
		usagePercent = float64(usedBytes) / float64(totalBytes) * 100
	}

	return GPUMemoryInfo{
		Index:        index,
		Name:         name,
		Vendor:       VendorAMD,
		TotalVRAM:    totalBytes,
		UsedVRAM:     usedBytes,
		FreeVRAM:     freeBytes,
		UsagePercent: usagePercent,
		SharedMemory: shared,
	}
}

func looksLikeRocmMemInfoHeader(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "device") && strings.Contains(lower, "memory")
}

// getIntelGPUMemory queries Intel GPUs via xpu-smi, intel_gpu_top, or
// clinfo (in that order). xpu-smi is the canonical Intel tool but
// requires the separate xpumanager package; clinfo ships with the
// OpenCL ICD loader and is present in most oneAPI base images, so it
// serves as the last-resort fallback.
func getIntelGPUMemory() []GPUMemoryInfo {
	if gpus := getIntelXPUSMI(); len(gpus) > 0 {
		return gpus
	}
	if gpus := getIntelGPUTop(); len(gpus) > 0 {
		return gpus
	}
	// clinfo enumerates every OpenCL platform, so guard the
	// subprocess with the detected GPU list: non-Intel hosts skip
	// it entirely.
	if !hasGPUVendor(VendorIntel) {
		return nil
	}
	var out []GPUMemoryInfo
	for _, g := range getCLInfoGPUMemory() {
		if g.Vendor == VendorIntel {
			out = append(out, g)
		}
	}
	return out
}

// ghwCards returns the GPUs ghw observed, or nil when it could not
// enumerate at all, which it does whenever no pci.ids database is
// present on the host. Uses the package-level cache in GPUs() so the
// call is free after the first invocation.
func ghwCards() []*gpu.GraphicsCard {
	cards, err := GPUs()
	if err != nil {
		return nil
	}
	return cards
}

// hasGPUVendor reports whether a GPU of the given vendor is present,
// consulting ghw first and then sysfs. The sysfs leg matters because it
// is the only one that works on images with no pci.ids database, where
// ghw enumeration fails outright.
func hasGPUVendor(vendor string) bool {
	if ghwHasVendor(ghwCards(), vendor) {
		return true
	}
	for _, g := range scanSysfsGPUs(defaultSysfsDRMPath) {
		if g.Vendor == vendor {
			return true
		}
	}
	return gpuListHasVendor(platformGPUMemory(), vendor)
}

// getIntelXPUSMI queries Intel GPUs using xpu-smi
func getIntelXPUSMI() []GPUMemoryInfo {
	if _, err := exec.LookPath("xpu-smi"); err != nil {
		return nil
	}

	// Get device list
	cmd := exec.Command("xpu-smi", "discovery", "--json")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("xpu-smi discovery failed", "error", err, "stderr", stderr.String())
		return nil
	}

	// Parse JSON output
	var result struct {
		DeviceList []struct {
			DeviceID                int    `json:"device_id"`
			DeviceName              string `json:"device_name"`
			VendorName              string `json:"vendor_name"`
			MemoryPhysicalSizeBytes uint64 `json:"memory_physical_size_byte"`
		} `json:"device_list"`
	}

	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		xlog.Debug("failed to parse xpu-smi discovery output", "error", err)
		return nil
	}

	var gpus []GPUMemoryInfo

	for _, device := range result.DeviceList {
		// Get memory usage for this device
		statsCmd := exec.Command("xpu-smi", "stats", "-d", strconv.Itoa(device.DeviceID), "--json")

		var statsStdout bytes.Buffer
		statsCmd.Stdout = &statsStdout

		usedBytes := uint64(0)
		if err := statsCmd.Run(); err == nil {
			var stats struct {
				DeviceID   int    `json:"device_id"`
				MemoryUsed uint64 `json:"memory_used"`
			}
			if err := json.Unmarshal(statsStdout.Bytes(), &stats); err == nil {
				usedBytes = stats.MemoryUsed
			}
		}

		totalBytes := device.MemoryPhysicalSizeBytes
		freeBytes := uint64(0)
		if totalBytes > usedBytes {
			freeBytes = totalBytes - usedBytes
		}

		usagePercent := 0.0
		if totalBytes > 0 {
			usagePercent = float64(usedBytes) / float64(totalBytes) * 100
		}

		gpus = append(gpus, GPUMemoryInfo{
			Index:        device.DeviceID,
			Name:         device.DeviceName,
			Vendor:       VendorIntel,
			TotalVRAM:    totalBytes,
			UsedVRAM:     usedBytes,
			FreeVRAM:     freeBytes,
			UsagePercent: usagePercent,
		})
	}

	return gpus
}

// intelGPUTopArgs returns flags for a single JSON sample from intel_gpu_top.
// Do not use -s 1: on current intel_gpu_top, -s is the refresh period in
// milliseconds and the default iteration count is infinite, which blocks startup.
func intelGPUTopArgs() []string {
	return []string{"-J", "-n", "1"}
}

// getIntelGPUTop queries Intel GPUs using intel_gpu_top
func getIntelGPUTop() []GPUMemoryInfo {
	if _, err := exec.LookPath("intel_gpu_top"); err != nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "intel_gpu_top", intelGPUTopArgs()...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("intel_gpu_top failed", "error", err, "stderr", stderr.String(), "stdout", stdout.String())
		return nil
	}

	// Parse JSON output - intel_gpu_top outputs NDJSON
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) == 0 {
		return nil
	}

	// Take the last complete JSON object
	var lastJSON string
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "{") {
			lastJSON = lines[i]
			break
		}
	}

	if lastJSON == "" {
		return nil
	}

	var result struct {
		Engines map[string]any `json:"engines"`
		// Memory info if available
	}

	if err := json.Unmarshal([]byte(lastJSON), &result); err != nil {
		xlog.Debug("failed to parse intel_gpu_top output", "error", err)
		return nil
	}

	// intel_gpu_top doesn't always provide memory info
	// Return empty if we can't get useful data
	return nil
}

// isNVIDIAIntegratedGPU reports whether the host is an NVIDIA SoC with an
// integrated GPU that shares system RAM (unified memory). Covers the Jetson
// Tegra family (Orin, Xavier, Nano, AGX Thor) and SBSA-style NVIDIA SoCs such
// as the DGX Spark (GB10). nvidia-smi may be absent or unreliable on these
// hosts (notably when running under docker without NVML capability), so we
// detect via sysfs. Works both on the host and inside containers that mount
// /sys normally.
func isNVIDIAIntegratedGPU() bool {
	if data, err := os.ReadFile("/sys/devices/soc0/family"); err == nil {
		if strings.TrimSpace(string(data)) == "Tegra" {
			return true
		}
	}
	if data, err := os.ReadFile("/sys/devices/soc0/soc_id"); err == nil {
		// JEDEC manufacturer 0x0426 = NVIDIA ("jep106:0426[:<soc>]").
		if strings.HasPrefix(strings.TrimSpace(string(data)), "jep106:0426") {
			return true
		}
	}
	return false
}

// nvidiaIntegratedGPUName derives a human-readable device name for an NVIDIA
// unified-memory SoC without relying on nvidia-smi. Priority: device-tree
// model (populated on Jetson) → soc0/machine (some Jetson devkits) → soc_id
// lookup (SBSA SoCs expose JEDEC IDs) → generic fallbacks.
func nvidiaIntegratedGPUName() string {
	if data, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		if s := strings.TrimRight(string(data), "\x00 \n"); s != "" {
			return s
		}
	}
	if data, err := os.ReadFile("/sys/devices/soc0/machine"); err == nil {
		if s := strings.TrimSpace(string(data)); s != "" {
			return s
		}
	}
	if data, err := os.ReadFile("/sys/devices/soc0/soc_id"); err == nil {
		s := strings.TrimSpace(string(data))
		switch {
		case strings.HasPrefix(s, "jep106:0426:8901"):
			return "NVIDIA GB10"
		case strings.HasPrefix(s, "jep106:0426"):
			return "NVIDIA iGPU"
		}
	}
	if data, err := os.ReadFile("/sys/devices/soc0/family"); err == nil {
		if strings.TrimSpace(string(data)) == "Tegra" {
			return "NVIDIA Jetson"
		}
	}
	return "NVIDIA iGPU"
}

// getNVIDIAIntegratedGPUMemory detects NVIDIA unified-memory integrated GPUs
// (Jetson, DGX Spark/GB10, Thor) and reports system RAM figures as VRAM.
// Used as a fallback when nvidia-smi is missing or failing.
func getNVIDIAIntegratedGPUMemory() []GPUMemoryInfo {
	if !isNVIDIAIntegratedGPU() {
		return nil
	}

	name := nvidiaIntegratedGPUName()

	ramInfo, err := GetSystemRAMInfo()
	if err != nil {
		xlog.Debug("NVIDIA integrated GPU detected but failed to get system RAM", "error", err, "device", name)
		return []GPUMemoryInfo{{
			Index:  0,
			Name:   name,
			Vendor: VendorNVIDIA,
		}}
	}

	usagePercent := 0.0
	if ramInfo.Total > 0 {
		usagePercent = float64(ramInfo.Used) / float64(ramInfo.Total) * 100
	}

	xlog.Debug("NVIDIA integrated GPU detected (unified memory)", "device", name, "total_ram", ramInfo.Total)
	return []GPUMemoryInfo{{
		Index:        0,
		Name:         name,
		Vendor:       VendorNVIDIA,
		TotalVRAM:    ramInfo.Total,
		UsedVRAM:     ramInfo.Used,
		FreeVRAM:     ramInfo.Free,
		UsagePercent: usagePercent,
	}}
}

// GetResourceInfo returns GPU info if available, otherwise system RAM info
func GetResourceInfo() ResourceInfo {
	gpus := GetGPUMemoryUsage()

	// An operator-set VRAM total says the host has GPU memory even when no
	// tool lists the devices.
	if len(gpus) > 0 || VRAMTotalOverride() > 0 {
		// GPU available - return GPU info, plus system RAM for the UI and CPU offload (#12834)
		aggregate := GetGPUAggregateInfo()
		ramInfo, err := GetSystemRAMInfo()
		if err != nil {
			xlog.Debug("failed to get system RAM info", "error", err)
		}
		return ResourceInfo{
			Type:      "gpu",
			Available: true,
			GPUs:      gpus,
			RAM:       ramInfo,
			Aggregate: AggregateMemoryInfo{
				TotalMemory:  aggregate.TotalVRAM,
				UsedMemory:   aggregate.UsedVRAM,
				FreeMemory:   aggregate.FreeVRAM,
				UsagePercent: aggregate.UsagePercent,
				GPUCount:     aggregate.GPUCount,
				UsageUnknown: aggregate.UsageUnknown,
			},
		}
	}

	// No GPU - fall back to system RAM
	ramInfo, err := GetSystemRAMInfo()
	if err != nil {
		xlog.Debug("failed to get system RAM info", "error", err)
		return ResourceInfo{
			Type:      "ram",
			Available: false,
			Aggregate: AggregateMemoryInfo{},
		}
	}

	return ResourceInfo{
		Type:      "ram",
		Available: true,
		GPUs:      nil,
		RAM:       ramInfo,
		Aggregate: AggregateMemoryInfo{
			TotalMemory:  ramInfo.Total,
			UsedMemory:   ramInfo.Used,
			FreeMemory:   ramInfo.Free,
			UsagePercent: ramInfo.UsagePercent,
			GPUCount:     0,
		},
	}
}

// GetResourceAggregateInfo returns aggregate memory info (GPU if available, otherwise RAM)
// This is used by the memory reclaimer to check memory usage
func GetResourceAggregateInfo() AggregateMemoryInfo {
	// The VRAM budget is applied exactly once, upstream: the GPU-branch
	// Aggregate is sourced from GetGPUAggregateInfo, which already caps
	// total/free/used against DefaultVRAMBudget. Re-applying b.Apply here would
	// double-cap: Apply resolves a percentage budget as a fraction of its input
	// total, so a second pass shrinks the already-shrunk total again (P*(P*T)
	// instead of P*T) and corrupts UsagePercent read by the memory reclaimer.
	// The RAM branch is never budgeted (the budget is VRAM-only). So this
	// boundary must return the aggregate unchanged.
	return GetResourceInfo().Aggregate
}

// getVulkanGPUMemory queries GPUs using vulkaninfo as a fallback.
// Note: vulkaninfo JSON is a Vulkan Profiles export and does not include
// VkPhysicalDeviceMemoryProperties, so memory heaps are parsed from text output.
func getVulkanGPUMemory() []GPUMemoryInfo {
	if _, err := exec.LookPath("vulkaninfo"); err != nil {
		return nil
	}

	cmd := exec.Command("vulkaninfo", "--text")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("vulkaninfo failed", "error", err, "stderr", stderr.String())
		return nil
	}

	return parseVulkanGPUMemoryText(strings.NewReader(stdout.String()))

}

type vulkanGPUTextInfo struct {
	index      int
	name       string
	deviceType string
	totalVRAM  uint64
	budgetVRAM uint64
	usageVRAM  uint64
}

func parseVulkanGPUMemoryText(r io.Reader) []GPUMemoryInfo {
	var gpus []GPUMemoryInfo
	var current *vulkanGPUTextInfo

	inMemoryProperties := false
	inMemoryHeaps := false
	inHeap := false
	heapSize := uint64(0)
	heapBudget := uint64(0)
	heapUsage := uint64(0)
	heapDeviceLocal := false

	flushHeap := func() {
		if current != nil && inHeap && heapDeviceLocal {
			current.totalVRAM += heapSize
			current.usageVRAM += heapUsage
			current.budgetVRAM += heapBudget
		}
		heapSize = 0
		heapBudget = 0
		heapUsage = 0
		heapDeviceLocal = false
		inHeap = false
	}

	flushGPU := func() {
		if current == nil || current.totalVRAM == 0 || current.deviceType == "PHYSICAL_DEVICE_TYPE_CPU" {
			return
		}

		if current.usageVRAM == 0 && current.budgetVRAM != 0 {
			current.usageVRAM = current.totalVRAM - current.budgetVRAM
		} else if current.usageVRAM != 0 && current.budgetVRAM == 0 {
			current.budgetVRAM = current.totalVRAM - current.usageVRAM
		} else if current.usageVRAM == 0 && current.budgetVRAM == 0 {
			current.usageVRAM = 0
			current.budgetVRAM = current.totalVRAM
		}

		usagePercent := float64(current.usageVRAM) / float64(current.totalVRAM) * float64(100.0)

		gpus = append(gpus, GPUMemoryInfo{
			Index:        current.index,
			Name:         current.name,
			Vendor:       VendorVulkan,
			TotalVRAM:    current.totalVRAM,
			UsedVRAM:     current.usageVRAM,
			FreeVRAM:     current.budgetVRAM,
			UsagePercent: usagePercent,
		})
	}

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		if index, ok := parseVulkanGPUHeader(line); ok {
			flushHeap()
			flushGPU()
			current = &vulkanGPUTextInfo{index: index}
			inMemoryProperties = false
			inMemoryHeaps = false
			continue
		}

		if current == nil {
			continue
		}

		if strings.HasPrefix(line, "deviceType") {
			current.deviceType = parseVulkanValue(line)
			continue
		}

		if strings.HasPrefix(line, "deviceName") {
			current.name = parseVulkanValue(line)
			continue
		}

		if line == "VkPhysicalDeviceMemoryProperties:" {
			inMemoryProperties = true
			inMemoryHeaps = false
			flushHeap()
			continue
		}

		if !inMemoryProperties {
			continue
		}

		if strings.HasPrefix(line, "memoryHeaps:") {
			inMemoryHeaps = true
			continue
		}

		if strings.HasPrefix(line, "memoryTypes:") {
			flushHeap()
			inMemoryProperties = false
			inMemoryHeaps = false
			continue
		}

		if !inMemoryHeaps {
			continue
		}

		if strings.HasPrefix(line, "memoryHeaps[") {
			flushHeap()
			inHeap = true
			continue
		}

		if !inHeap {
			continue
		}

		if strings.HasPrefix(line, "size") {
			if size, ok := parseVulkanUintValue(line); ok {
				heapSize = size
			}
			continue
		}

		if strings.HasPrefix(line, "budget") {
			if budget, ok := parseVulkanUintValue(line); ok {
				heapBudget = budget
			}
			continue
		}

		if strings.HasPrefix(line, "usage") {
			if usage, ok := parseVulkanUintValue(line); ok {
				heapUsage = usage
			}
			continue
		}

		if strings.Contains(line, "MEMORY_HEAP_DEVICE_LOCAL_BIT") {
			heapDeviceLocal = true
		}
	}

	flushHeap()
	flushGPU()

	return gpus
}

func parseVulkanGPUHeader(line string) (int, bool) {
	if !strings.HasPrefix(line, "GPU") || !strings.HasSuffix(line, ":") {
		return 0, false
	}

	index, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(line, "GPU"), ":"))
	if err != nil {
		return 0, false
	}

	return index, true
}

func parseVulkanValue(line string) string {
	_, value, ok := strings.Cut(line, "=")
	if !ok {
		return ""
	}

	return strings.TrimSpace(value)
}

func parseVulkanUintValue(line string) (uint64, bool) {
	value := parseVulkanValue(line)
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return 0, false
	}

	parsed, err := strconv.ParseUint(fields[0], 0, 64)
	if err != nil {
		return 0, false
	}

	return parsed, true
}

// getAppleGPUMemory detects Apple Silicon GPUs using system_profiler (macOS only).
// Apple Silicon uses unified memory, so GPU memory is reported as system RAM.
func getAppleGPUMemory() []GPUMemoryInfo {
	if _, err := exec.LookPath("system_profiler"); err != nil {
		return nil
	}

	cmd := exec.Command("system_profiler", "SPDisplaysDataType", "-json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		xlog.Debug("system_profiler failed", "error", err, "stderr", stderr.String())
		return nil
	}

	var result struct {
		SPDisplaysDataType []struct {
			Name       string `json:"_name"`
			Model      string `json:"sppci_model"`
			Cores      string `json:"sppci_cores"`
			DeviceType string `json:"sppci_device_type"`
			Vendor     string `json:"spdisplays_vendor"`
		} `json:"SPDisplaysDataType"`
	}

	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		xlog.Debug("failed to parse system_profiler output", "error", err)
		return nil
	}

	var gpus []GPUMemoryInfo
	for i, display := range result.SPDisplaysDataType {
		if display.DeviceType != "spdisplays_gpu" {
			continue
		}
		if !strings.Contains(strings.ToLower(display.Vendor), "apple") {
			continue
		}

		name := display.Model
		if name == "" {
			name = display.Name
		}
		if name == "" {
			name = "Apple GPU"
		}

		// Apple Silicon uses unified memory — report system RAM
		ramInfo, err := GetSystemRAMInfo()
		if err != nil {
			xlog.Debug("Apple GPU detected but failed to get system RAM", "error", err)
			gpus = append(gpus, GPUMemoryInfo{
				Index:  i,
				Name:   name,
				Vendor: VendorApple,
			})
			continue
		}

		usagePercent := 0.0
		if ramInfo.Total > 0 {
			usagePercent = float64(ramInfo.Used) / float64(ramInfo.Total) * 100
		}

		xlog.Debug("Apple Silicon GPU detected (unified memory)", "device", name, "total_ram", ramInfo.Total)
		gpus = append(gpus, GPUMemoryInfo{
			Index:        i,
			Name:         name,
			Vendor:       VendorApple,
			TotalVRAM:    ramInfo.Total,
			UsedVRAM:     ramInfo.Used,
			FreeVRAM:     ramInfo.Free,
			UsagePercent: usagePercent,
		})
	}

	return gpus
}
