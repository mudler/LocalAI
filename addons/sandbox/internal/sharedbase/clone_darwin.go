// SPDX-License-Identifier: MIT

package sharedbase

import "golang.org/x/sys/unix"

// cloneTree makes dst, which must not exist, an APFS clone of the folder src:
// the copy shares the disk blocks of the files until one of them is written.
func cloneTree(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}
