//go:build !windows

// SPDX-License-Identifier: MIT

// Package access_test is the acceptance suite of per-user add-on access. It
// runs the foundation cluster (one add-on owner and two frontends, each a real
// server process with its own listener, one account database) with two
// fixture add-ons that declare every surface a person can reach an add-on
// through, and asks each surface over HTTP as an administrator and as people
// with different add-on lists.
package access_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mudler/LocalAI/tests/addons/foundation/cluster"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestAccess(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Per-user add-on access acceptance")
}

// paths are the executables the cluster runs. FOUNDATION_FIXTURE,
// FOUNDATION_SERVER and FOUNDATION_MOCK name built ones, as in the foundation
// suite; each is built when unset.
var paths cluster.Paths

var _ = BeforeSuite(func() {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	scratch, err := os.MkdirTemp("", "access-bin-*")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = os.RemoveAll(scratch) })
	build := func(env, out, pkg string, extra ...string) string {
		if p := os.Getenv(env); p != "" {
			return p
		}
		target := filepath.Join(scratch, out)
		args := append([]string{"build", "-p", "2", "-tags", "auth,nosqlite,purego_utp", "-o", target}, extra...)
		cmd := exec.Command("go", append(args, pkg)...) // #nosec G204 -- the suite builds the programs it runs
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(b))
		return target
	}
	paths.Fixture = build("FOUNDATION_FIXTURE", "fixture-addon", "./tests/addons/fixture/cmd")
	paths.Server = build("FOUNDATION_SERVER", "ui-test-server", "./tests/e2e-ui")
	paths.Mock = build("FOUNDATION_MOCK", "mock-backend", "./tests/e2e/mock-backend")
})

// start brings a cluster up in a fresh directory and takes it down at the end
// of the container. Package directories are read-only, so the cleanup restores
// permissions first.
func start(pkgs ...cluster.Package) *cluster.Cluster {
	GinkgoHelper()
	dir, err := os.MkdirTemp("", "access-cluster-*")
	Expect(err).NotTo(HaveOccurred())
	c, err := cluster.New(dir, paths)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() {
		c.Down()
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
			if e == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
		_ = os.RemoveAll(dir)
	})
	for _, p := range pkgs {
		Expect(c.Library.Add(p, c.Effects)).To(Succeed())
	}
	Expect(c.Up()).To(Succeed())
	return c
}
