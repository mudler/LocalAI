// SPDX-License-Identifier: MIT
package ociimage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Forget that does not finish", func() {
	var (
		cacheDir, ref, dir string
		ctx                = context.Background()
	)

	BeforeEach(func() {
		cacheDir = GinkgoT().TempDir()
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("forget")))
		ref = "reg.example/tools@" + digest
		dir = filepath.Join(cacheDir, Key(digest))
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		// The files of every layout: the ext4 pair, the gVisor archive and
		// tree marker, and env.json.
		for _, f := range []string{"env.json", "root.ext4", "vmlinux", "rootfs.tar.gz", "complete"} {
			Expect(os.WriteFile(filepath.Join(dir, f), []byte("[]"), 0o600)).To(Succeed())
		}
		DeferCleanup(func() { removeTree = RemoveTree })
	})

	// partly deletes the root file system and leaves both markers.
	partly := func(d string) { Expect(os.Remove(filepath.Join(d, "root.ext4"))).To(Succeed()) }

	expectNoEntry := func() {
		Expect(Cached(ctx, cacheDir, ref)).To(BeFalse())
		Expect(filepath.Join(dir, "env.json")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dir, "complete")).NotTo(BeAnExistingFile())
	}

	expectRetryCleans := func() {
		removeTree = RemoveTree
		Expect(Forget(ctx, cacheDir, ref)).To(Succeed())
		left, err := os.ReadDir(cacheDir)
		Expect(err).NotTo(HaveOccurred())
		Expect(left).To(BeEmpty())
	}

	It("leaves no entry that reads as complete when the deletion fails", func() {
		removeTree = func(d string) error {
			partly(d)
			return errors.New("input/output error")
		}
		Expect(Forget(ctx, cacheDir, ref)).To(MatchError(ContainSubstring("input/output error")))
		expectNoEntry()
		expectRetryCleans()
	})

	It("leaves no entry that reads as complete when the process stops", func() {
		removeTree = func(d string) error {
			partly(d)
			panic("stopped")
		}
		Expect(func() { _ = Forget(ctx, cacheDir, ref) }).To(PanicWith("stopped"))
		expectNoEntry()
		expectRetryCleans()
	})
})
