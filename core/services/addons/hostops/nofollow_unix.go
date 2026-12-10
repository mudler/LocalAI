// SPDX-License-Identifier: MIT
//go:build !windows

package hostops

import "syscall"

// syscallNoFollow makes open fail on a symbolic link in the last element.
const syscallNoFollow = syscall.O_NOFOLLOW

// syscallNonBlock keeps the open of a pipe that took the place of a file from
// waiting for a writer.
const syscallNonBlock = syscall.O_NONBLOCK
