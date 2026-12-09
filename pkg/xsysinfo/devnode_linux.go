//go:build linux

// SPDX-License-Identifier: MIT
package xsysinfo

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// charDeviceNumber returns the "major:minor" of the character device at
// path, in the form the kernel writes to a sysfs dev attribute. Symlinks
// are followed.
func charDeviceNumber(path string) (string, bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return "", false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	rdev := uint64(st.Rdev) // #nosec G115 -- Rdev is a device number, never negative.
	return fmt.Sprintf("%d:%d", unix.Major(rdev), unix.Minor(rdev)), true
}
