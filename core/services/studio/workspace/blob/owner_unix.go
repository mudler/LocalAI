//go:build unix

package blob

import (
	"os"
	"syscall"
)

// ownedByUs reports whether the user of this process owns the file.
func ownedByUs(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == os.Getuid()
}

// private reports whether no other user has access to the file.
func private(st os.FileInfo) bool { return st.Mode().Perm()&0o077 == 0 }
