//go:build !darwin

package xsysinfo

import "github.com/mudler/memory"

// availableMemory returns the memory that a new process can take. The total is
// used on macOS only.
func availableMemory(_ uint64) uint64 {
	return memory.AvailableMemory()
}
