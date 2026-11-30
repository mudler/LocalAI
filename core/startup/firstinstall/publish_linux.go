// SPDX-License-Identifier: MIT
package firstinstall

import "golang.org/x/sys/unix"

func publish(stage, data string) error {
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, data, unix.RENAME_NOREPLACE)
}
