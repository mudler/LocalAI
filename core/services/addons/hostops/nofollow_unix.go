// SPDX-License-Identifier: MIT
//go:build !windows

package hostops

import "syscall"

// syscallNoFollow makes an open by path fail on a symbolic link in the last
// element. os.Root.OpenFile does not: it follows a link that stays inside the
// root, whatever the flag says. A caller of os.Root that must refuse a link
// compares what Lstat said with the open file (os.SameFile).
const syscallNoFollow = syscall.O_NOFOLLOW

// syscallNonBlock keeps the open of a pipe that took the place of a file from
// waiting for a writer.
const syscallNonBlock = syscall.O_NONBLOCK
