//go:build !windows

// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Backup storage estimate of sparse files", func() {
	It("counts the allocated size of a sparse disk, not its logical size", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		dir := filepath.Join(r.root, "data", addon, "run", "kvm", "0123456789ab")
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		disk := filepath.Join(dir, "upper.ext4")
		f, e := os.Create(disk)
		Expect(e).NotTo(HaveOccurred())
		// A 1 GiB disk with one small extent written, as a fresh VM disk.
		Expect(f.Truncate(1 << 30)).To(Succeed())
		_, e = f.WriteAt([]byte("superblock"), 1<<20)
		Expect(e).NotTo(HaveOccurred())
		Expect(f.Close()).To(Succeed())
		info, e := os.Stat(disk)
		Expect(e).NotTo(HaveOccurred())
		if info.Sys().(*syscall.Stat_t).Blocks*512 >= 1<<20 {
			Skip("the test filesystem does not keep holes")
		}
		Expect(os.WriteFile(filepath.Join(r.root, "data", addon, "note.txt"), []byte("kept"), 0o600)).To(Succeed())
		// Far less than the logical size, plenty for what the copy writes.
		r.rec.SetFree(func(string) (uint64, error) { return 128 << 20, nil })
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		copied, e := os.Stat(filepath.Join(r.root, "backups", addon, rc.ID, "data", "run", "kvm", "0123456789ab", "upper.ext4"))
		Expect(e).NotTo(HaveOccurred())
		Expect(copied.Size()).To(Equal(int64(1 << 30)))
		Expect(copied.Sys().(*syscall.Stat_t).Blocks * 512).To(BeNumerically("<", 1<<20))
	})
})
