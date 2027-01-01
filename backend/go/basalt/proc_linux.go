//go:build linux

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

// setChildAttrs makes the kernel kill a child when this process dies; see
// lineengine.SetChildAttrs.
func setChildAttrs(cmd *exec.Cmd) { lineengine.SetChildAttrs(cmd) }

// processRSS returns the resident memory of a process in bytes, or 0.
func processRSS(pid int) uint64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(l, "VmRSS:"); ok {
			f := strings.Fields(rest)
			if len(f) > 0 {
				kb, _ := strconv.ParseUint(f[0], 10, 64)
				return kb * 1024
			}
		}
	}
	return 0
}
