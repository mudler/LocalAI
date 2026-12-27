package xsysinfo

import (
	"fmt"

	"github.com/mudler/memory"
	"github.com/mudler/xlog"
	"golang.org/x/sys/unix"
)

// availableMemory returns the memory that a new process can take.
//
// memory.AvailableMemory() counts only the free, purgeable and speculative
// pages on macOS. It leaves out the file cache, so a host that has read a
// large model file looks almost full. The counters here come from sysctl,
// which works in the CGO_ENABLED=0 release binaries.
func availableMemory(total uint64) uint64 {
	var err error
	read := func(name string) uint64 {
		raw, e := unix.SysctlRaw(name)
		if e != nil {
			err = fmt.Errorf("%s: %w", name, e)
			return 0
		}
		v, ok := sysctlCounter(raw)
		if !ok {
			err = fmt.Errorf("%s: unexpected size %d", name, len(raw))
		}
		return v
	}
	pageSize := read("vm.pagesize")
	pages := macOSPageCounts{
		Free:       read("vm.page_free_count"),
		Purgeable:  read("vm.page_purgeable_count"),
		FileBacked: read("vm.page_pageable_external_count"),
	}
	if err != nil || pageSize == 0 {
		// The library figure is too low, which is the safe direction.
		xlog.Debug("failed to read the macOS page counters", "error", err)
		return memory.AvailableMemory()
	}
	return macOSAvailableMemory(total, pageSize, pages)
}
