package main

import (
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

// cleanExecutable checks that p is an absolute path to a regular file and
// returns it cleaned. The engine and the image encoder are started from
// paths taken from model options or the environment, so a relative or
// non-file path is refused before it reaches exec.
func cleanExecutable(p string) (string, error) { return lineengine.CleanExecutable(p) }

// resolveInterpreter turns the python option into a program to start: a bare
// name is looked up in PATH, anything else must pass cleanExecutable.
func resolveInterpreter(name string) (string, error) {
	if name == "" {
		name = "python3"
	}
	if !strings.ContainsRune(name, filepath.Separator) {
		return exec.LookPath(name)
	}
	return cleanExecutable(name)
}
