//go:build !linux

package main

import (
	"os/exec"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

// Basalt runs on Linux only; elsewhere the backend builds for vet and tests,
// and the child ends when its stdin closes at parent exit.
func setChildAttrs(cmd *exec.Cmd) { lineengine.SetChildAttrs(cmd) }

func processRSS(pid int) uint64 { return 0 }
