// SPDX-License-Identifier: MIT
//go:build linux || darwin

package firstinstall

import (
	"os"
	"syscall"
)

func ownedDirectory(_ string, info os.FileInfo) bool {
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(s.Uid) == os.Geteuid()
}
