package xsysinfo

import "encoding/binary"

// The arithmetic of the macOS available memory. It has no build tag, so the
// tests run on every platform.

// macOSReserveDivisor sets the part of the file cache that is not counted as
// available, as a fraction of the RAM.
//
// macOS does not give up all of its file cache: it starts to swap while some
// is still resident. On a 16 GiB Apple Silicon host, filled with memory until
// the first swapout, 1.7 to 2.8 GiB of file cache remained.
const macOSReserveDivisor = 8

// macOSPageCounts are the kernel page counters that the calculation reads.
type macOSPageCounts struct {
	// Free is vm.page_free_count. It does not include speculative pages.
	Free uint64
	// Purgeable is vm.page_purgeable_count: anonymous memory that its owner
	// lets the kernel discard.
	Purgeable uint64
	// FileBacked is vm.page_pageable_external_count: the file cache, active,
	// inactive and speculative.
	FileBacked uint64
}

// macOSAvailableMemory returns the bytes that a new process can take before
// macOS has to swap: the free pages, the purgeable pages, and the file cache
// above the reserve.
//
// Anonymous memory that macOS could compress is not counted.
func macOSAvailableMemory(total, pageSize uint64, pages macOSPageCounts) uint64 {
	reserve := min(pages.FileBacked, total/pageSize/macOSReserveDivisor)
	available := pages.Free + pages.Purgeable + pages.FileBacked - reserve
	return min(available*pageSize, total)
}

// sysctlCounter decodes the raw value of a counter sysctl. The kernel exports
// some page counters as 32 bits and others as 64 bits.
func sysctlCounter(raw []byte) (uint64, bool) {
	switch len(raw) {
	case 4:
		return uint64(binary.LittleEndian.Uint32(raw)), true
	case 8:
		return binary.LittleEndian.Uint64(raw), true
	}
	return 0, false
}
