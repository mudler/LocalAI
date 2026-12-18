//go:build !windows

package sidecar

import (
	"os/exec"
	"syscall"
)

// termGroup and killGroup signal the whole process group of the child, so
// a process it starts (an engine) ends with it.
func termGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
}

func killGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// setChildAttrs puts the child in its own process group (so a signal can
// reach what it starts), plus the per-OS extras in setDeathSignal.
func setChildAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	setDeathSignal(cmd.SysProcAttr)
}
