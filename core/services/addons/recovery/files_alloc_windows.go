//go:build windows

// SPDX-License-Identifier: MIT
package recovery

import "io/fs"

// copiedSize is the disk space a backup copy of the file takes. A copy on
// Windows does not keep holes, so it takes the logical size.
func copiedSize(info fs.FileInfo) int64 {
	return info.Size()
}
