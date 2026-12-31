//go:build linux

package lineengine

import (
	"os/exec"
	"runtime"
	"syscall"
)

// SetChildAttrs makes the kernel kill the engine when this process dies, so
// a crashed or SIGKILLed backend cannot leave an engine holding GPU memory.
// Closing the engine's stdin (which also happens when we die) ends its serve
// loop too, but only between requests; PDEATHSIG covers a request in flight.
func SetChildAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// lockThreadForChild pins the calling goroutine to its OS thread for good.
// PDEATHSIG fires when the thread that created the child exits, not the
// process; the supervising goroutine keeps that thread alive until the child
// is reaped.
func lockThreadForChild() { runtime.LockOSThread() }
