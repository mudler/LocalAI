package xsysinfo

// The Apple GPU memory figures. There is no build tag here, so the arithmetic
// is tested on every platform.

// appleWiredLimit returns how much of the RAM macOS lets the GPU wire.
//
// Apple Silicon has one memory for CPU and GPU, but the GPU cannot take all
// of it: a 16 GiB M4 stops at 11.84 GiB. wiredLimitMB is the sysctl
// iogpu.wired_limit_mb, 0 unless the user moved the limit. metal asks Metal
// for recommendedMaxWorkingSetSize and returns 0 when it cannot.
func appleWiredLimit(ram, wiredLimitMB uint64, metal func() uint64) uint64 {
	if wiredLimitMB > 0 {
		return min(wiredLimitMB<<20, ram)
	}
	if v := metal(); v > 0 {
		return min(v, ram)
	}
	// Two thirds is at or below the macOS default, so a failed query offers
	// too little memory rather than too much.
	return ram / 3 * 2
}

// appleGPUInfo describes an Apple GPU that may wire limit bytes of ram.
//
// macOS has no per-process view of what the other processes wired, so the free
// figure is the memory the host has available, capped at the limit.
func appleGPUInfo(name string, ram *SystemRAMInfo, limit uint64) GPUMemoryInfo {
	free := min(ram.Available, limit)
	info := GPUMemoryInfo{
		Name:      name,
		Vendor:    VendorApple,
		TotalVRAM: limit,
		UsedVRAM:  limit - free,
		FreeVRAM:  free,
	}
	if limit > 0 {
		info.UsagePercent = float64(info.UsedVRAM) / float64(limit) * 100
	}
	return info
}
