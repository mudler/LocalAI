// SPDX-License-Identifier: MIT
package firstinstall

import "golang.org/x/sys/unix"

func publish(stage, data string) error { return unix.RenamexNp(stage, data, unix.RENAME_EXCL) }
