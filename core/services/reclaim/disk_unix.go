//go:build !windows

package reclaim

import (
	"errors"
	"path/filepath"
	"syscall"
)

// statDisk returns the bytes free to an unprivileged user and the total bytes
// of the file system that holds path.
func statDisk(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.ToSlash(path), &st); err != nil {
		return 0, 0, err
	}
	if st.Bsize <= 0 {
		return 0, 0, errors.New("the file system reports no block size")
	}
	bs := uint64(st.Bsize)
	return int64(uint64(st.Bavail) * bs), int64(uint64(st.Blocks) * bs), nil
}
