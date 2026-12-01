//go:build !windows

// SPDX-License-Identifier: MIT
package recovery

import (
	"io/fs"
	"syscall"
)

// copiedSize is the disk space a backup copy of the file takes. copyPlain
// copies data extents only, so a sparse file such as a VM disk takes what it
// has allocated, not its logical size.
func copiedSize(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if allocated := int64(st.Blocks) * 512; allocated < info.Size() { // #nosec G115 -- a block count is never near the int64 limit
			return allocated
		}
	}
	return info.Size()
}
