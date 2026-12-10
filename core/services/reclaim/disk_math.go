package reclaim

import "errors"

// fsBytes turns the block counts of a statfs call into bytes. The counts are in
// units of the fragment size, frsize, which is the unit the file system
// reports its sizes in. Some file systems report a block size, bsize, that is
// only the preferred I/O size and differs from it. frsize is 0 on a system
// that does not report it, and then bsize is the unit.
func fsBytes(bsize, frsize int64, blocks, bavail uint64) (free, total int64, err error) {
	unit := frsize
	if unit <= 0 {
		unit = bsize
	}
	if unit <= 0 {
		return 0, 0, errors.New("the file system reports no block size")
	}
	u := uint64(unit)
	const maxInt64 = uint64(1<<63 - 1)
	if blocks > maxInt64/u || bavail > maxInt64/u {
		return 0, 0, errors.New("the file system reports a size that does not fit in 63 bits")
	}
	return int64(bavail * u), int64(blocks * u), nil
}

// DiskSpace returns the free and the total bytes of the file system that holds
// path, or of its nearest parent that exists.
func DiskSpace(path string) (free, total int64, err error) { return statDisk(path) }
