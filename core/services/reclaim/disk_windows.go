//go:build windows

package reclaim

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// statDisk returns the bytes free to the caller and the total bytes of the
// volume that holds path.
func statDisk(path string) (free, total int64, err error) {
	var avail, tot uint64
	if err := windows.GetDiskFreeSpaceEx(windows.StringToUTF16Ptr(filepath.FromSlash(path)), &avail, &tot, nil); err != nil {
		return 0, 0, err
	}
	return int64(avail), int64(tot), nil
}
