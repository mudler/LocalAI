package xsysinfo

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mudler/LocalAI/pkg/vrambudget"
	"github.com/mudler/xlog"
)

// Prefer the usually faster discrete cards unless a shared GPU provides
// enough extra headroom to fit substantially larger models.
const integratedFreeRatio = 2

type gpuPreference struct {
	mode   string
	budget vrambudget.Budget
}

var workerSelectionBudget atomic.Pointer[vrambudget.Budget]

// SetWorkerGPUSelectionBudget limits only the comparison of candidate GPUs.
// The frontend enforces the budget against the worker's uncapped reports.
func SetWorkerGPUSelectionBudget(raw string) {
	budget, err := vrambudget.Parse(raw)
	if err != nil {
		xlog.Warn("Ignoring invalid VRAM budget for GPU selection", "error", err)
	}
	if !budget.IsSet() {
		workerSelectionBudget.Store(nil)
		return
	}
	workerSelectionBudget.Store(&budget)
}

func currentGPUPreference(b vrambudget.Budget) gpuPreference {
	if worker := workerSelectionBudget.Load(); worker != nil {
		b = *worker
	}
	return gpuPreference{strings.ToLower(strings.TrimSpace(os.Getenv("LOCALAI_GPU_PREFERENCE"))), b}
}

// Cache only the class on this worker. Reconsider it when hardware or the
// budget changes, never because a model we loaded consumed the free memory.
var acceleratorChoice struct {
	sync.Mutex
	devices    []string
	preference gpuPreference
	mode       string
}

// HybridGPUPreference returns the mode for backend launches ("discrete",
// "integrated" or "all"), or "" on hosts without both classes of accelerator.
func HybridGPUPreference() string {
	preference := currentGPUPreference(DefaultVRAMBudget())
	acceleratorChoice.Lock()
	cached := acceleratorChoice.devices != nil && acceleratorChoice.preference == preference
	mode := acceleratorChoice.mode
	acceleratorChoice.Unlock()
	if !cached {
		_, mode = selectAccelerators(GetGPUMemoryUsage(), preference)
	}
	return mode
}

func selectedAccelerators(gpus []GPUMemoryInfo) []GPUMemoryInfo {
	selected, _ := selectAccelerators(gpus, currentGPUPreference(DefaultVRAMBudget()))
	return selected
}

func selectAccelerators(gpus []GPUMemoryInfo, preference gpuPreference) ([]GPUMemoryInfo, string) {
	gpus = plausibleDevices(gpus)
	var shared, discrete []GPUMemoryInfo
	devices := make([]string, 0, len(gpus))
	for _, g := range gpus {
		integrated := isSharedMemoryGPU(g)
		if integrated {
			shared = append(shared, g)
		} else {
			discrete = append(discrete, g)
		}
		devices = append(devices, fmt.Sprintf("%t:%s:%s:%q:%d", integrated, g.Vendor, g.BDF, g.Name, g.TotalVRAM))
	}
	slices.Sort(devices)
	acceleratorChoice.Lock()
	defer acceleratorChoice.Unlock()
	if acceleratorChoice.devices == nil || acceleratorChoice.preference != preference || !slices.Equal(acceleratorChoice.devices, devices) {
		acceleratorChoice.devices = devices
		acceleratorChoice.preference = preference
		acceleratorChoice.mode = acceleratorMode(shared, discrete, preference)
	}
	switch acceleratorChoice.mode {
	case "discrete":
		return discrete, "discrete"
	case "integrated":
		return shared, "integrated"
	default:
		return gpus, acceleratorChoice.mode
	}
}

func acceleratorMode(shared, discrete []GPUMemoryInfo, preference gpuPreference) string {
	if len(shared) == 0 || len(discrete) == 0 {
		return ""
	}
	switch preference.mode {
	case "discrete", "integrated", "all":
		return preference.mode
	}
	// An unknown discrete usage cannot establish the required advantage.
	free, sharedKnown := bestFreeVRAM(shared, preference.budget)
	bestDiscrete, discreteKnown := bestFreeVRAM(discrete, preference.budget)
	if sharedKnown && discreteKnown && free > 0 && free/integratedFreeRatio >= bestDiscrete {
		return "integrated"
	}
	return "discrete"
}

func bestFreeVRAM(gpus []GPUMemoryInfo, budget vrambudget.Budget) (uint64, bool) {
	var best uint64
	for _, g := range gpus {
		if g.UsageUnknown {
			return 0, false
		}
		// Compare capped figures without changing the physical counters.
		// The aggregate applies the actual budget once across selected cards.
		_, free := budget.Apply(g.TotalVRAM, g.FreeVRAM)
		best = max(best, free)
	}
	return best, true
}
