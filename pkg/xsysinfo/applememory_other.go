//go:build !darwin

package xsysinfo

// appleGPUMemoryLimit is only reached on macOS, where the Apple GPU is
// detected.
func appleGPUMemoryLimit(ram uint64) uint64 { return ram }
