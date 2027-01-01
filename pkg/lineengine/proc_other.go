//go:build !linux

package lineengine

import "os/exec"

// SetChildAttrs does nothing outside Linux: the child ends when its stdin
// closes at parent exit.
func SetChildAttrs(cmd *exec.Cmd) {}

func lockThreadForChild() {}
