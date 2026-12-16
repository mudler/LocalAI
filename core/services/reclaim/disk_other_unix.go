//go:build !windows && !linux

package reclaim

import (
	"path/filepath"
	"syscall"
)

// statDisk returns the bytes free to an unprivileged user and the total bytes
// of the file system that holds path. These systems report no fragment size
// in this call, so the block size is the unit.
func statDisk(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.ToSlash(path), &st); err != nil {
		return 0, 0, err
	}
	return fsBytes(int64(st.Bsize), 0, uint64(st.Blocks), uint64(st.Bavail))
}
