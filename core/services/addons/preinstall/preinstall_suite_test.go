// SPDX-License-Identifier: MIT
package preinstall_test

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPreinstall(t *testing.T) {
	// The owner refuses a symbolic link on its root.
	if dir, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		t.Setenv("TMPDIR", dir)
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on preinstall")
}
