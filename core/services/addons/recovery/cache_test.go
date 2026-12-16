// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Cache folders of the add-on data", func() {
	// withCache declares cache folders in the manifest of the installed
	// package and fills them, next to a plain folder that is backed up.
	withCache := func(r *rig) {
		GinkgoHelper()
		r.host.set(func(i *recovery.Info) {
			i.Receipt.Manifest.FeatureLevel = contract.DataFeatureLevel
			i.Receipt.Manifest.Data = &contract.DataSettings{Cache: []string{"images", "runsc", "bin/kvm"}}
		})
		data := filepath.Join(r.root, "data", addon)
		for _, f := range []string{"images/kvm/abc/root.ext4", "runsc/runsc", "bin/kvm/cloud-hypervisor", "bin/keep.txt"} {
			Expect(os.MkdirAll(filepath.Dir(filepath.Join(data, f)), 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(data, f), []byte("content of "+f), 0o600)).To(Succeed())
		}
	}
	candidate := func() staged {
		c := receipt("0.2.0", 1)
		c.Manifest.FeatureLevel = contract.DataFeatureLevel
		c.Manifest.Data = &contract.DataSettings{Cache: []string{"images", "runsc", "bin/kvm"}}
		return staged{c}
	}

	It("leaves the declared cache folders out of a backup, keeps everything else and verifies", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(5)
		withCache(r)
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		Expect(rc.Verified).To(BeTrue())
		dir := filepath.Join(r.root, "backups", addon, rc.ID)
		for _, gone := range []string{"images", "runsc", "bin/kvm"} {
			Expect(filepath.Join(dir, "data", gone)).NotTo(BeADirectory(), gone)
		}
		Expect(filepath.Join(dir, "data", "bin", "keep.txt")).To(BeAnExistingFile())
		Expect(filepath.Join(dir, "data", "note.txt")).To(BeAnExistingFile())
		Expect(r.rowsIn(filepath.Join(dir, "data", "tables", "databases", "r1.db"))).To(Equal(5))
		man, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
		Expect(e).NotTo(HaveOccurred())
		var m recovery.Manifest
		Expect(json.Unmarshal(man, &m)).To(Succeed())
		Expect(m.Cache).To(Equal([]string{"images", "runsc", "bin/kvm"}))
		for _, f := range m.Files {
			Expect(f.Path).NotTo(Or(HavePrefix("data/images/"), HavePrefix("data/runsc/"), HavePrefix("data/bin/kvm/")))
		}
		_, e = r.rec.Verify(context.Background(), addon, rc.ID)
		Expect(e).NotTo(HaveOccurred())
		// The cache stays in the live data.
		Expect(filepath.Join(r.root, "data", addon, "images", "kvm", "abc", "root.ext4")).To(BeAnExistingFile())
	})

	It("does not count the cache folders in the storage estimate", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(1)
		withCache(r)
		big := filepath.Join(r.root, "data", addon, "images", "big.img")
		f, e := os.Create(big)
		Expect(e).NotTo(HaveOccurred())
		Expect(f.Truncate(64 << 20)).To(Succeed()) // sparse: no real disk is used
		Expect(f.Close()).To(Succeed())
		// Room for the data and the margin, not for the cache.
		r.rec.SetFree(func(string) (uint64, error) { return 40 << 20, nil })
		_, e = r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
	})

	It("puts back the data and empty cache folders when an upgrade rolls back", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(4)
		r.closeDBs()
		withCache(r)
		r.host.start = func(dir string) error {
			// The candidate starts to write a new image and to migrate, then dies.
			Expect(os.WriteFile(filepath.Join(dir, "images", "half-written.part"), []byte("half"), 0o600)).To(Succeed())
			r.addRow("half-migrated")
			return errors.New("exit status 9")
		}
		_, e := r.rec.UpgradeReceipt(context.Background(), addon, candidate())
		Expect(e).To(HaveOccurred())
		Expect(errors.Is(e, recovery.ErrNeedsRecovery)).To(BeFalse())
		data := filepath.Join(r.root, "data", addon)
		Expect(r.rowsIn(r.dbPath())).To(Equal(4))
		Expect(filepath.Join(data, "note.txt")).To(BeAnExistingFile())
		Expect(filepath.Join(data, "bin", "keep.txt")).To(BeAnExistingFile())
		for _, c := range []string{"images", "runsc", "bin/kvm"} {
			info, e := os.Lstat(filepath.Join(data, c))
			Expect(e).NotTo(HaveOccurred(), c)
			Expect(info.IsDir()).To(BeTrue(), c)
			entries, e := os.ReadDir(filepath.Join(data, c))
			Expect(e).NotTo(HaveOccurred())
			Expect(entries).To(BeEmpty(), "%s holds what the candidate left", c)
		}
		Expect(r.host.info.Running).To(BeTrue())
	})

	It("gives empty cache folders back on an administrator's restore", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(3)
		withCache(r)
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		r.closeDBs()
		r.host.set(func(i *recovery.Info) { i.Running = false })
		_, e = r.rec.RestoreOp(context.Background(), r.admin(), "", addon, rc.ID, nil)
		Expect(e).NotTo(HaveOccurred())
		data := filepath.Join(r.root, "data", addon)
		Expect(r.rowsIn(r.dbPath())).To(Equal(3))
		Expect(filepath.Join(data, "images")).To(BeADirectory())
		Expect(filepath.Join(data, "bin", "kvm")).To(BeADirectory())
		Expect(filepath.Join(data, "images", "kvm")).NotTo(BeADirectory())
	})

	It("does not follow a cache folder that is a symbolic link, and gives back a real empty folder", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(2)
		r.closeDBs()
		r.host.set(func(i *recovery.Info) {
			i.Receipt.Manifest.FeatureLevel = contract.DataFeatureLevel
			i.Receipt.Manifest.Data = &contract.DataSettings{Cache: []string{"images"}}
		})
		outside := filepath.Join(r.root, "outside")
		Expect(os.MkdirAll(outside, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(outside, "secret"), []byte("not the add-on's"), 0o600)).To(Succeed())
		if err := os.Symlink(outside, filepath.Join(r.root, "data", addon, "images")); err != nil {
			if runtime.GOOS == "windows" {
				Skip("this Windows account cannot make symbolic links: " + err.Error())
			}
			Expect(err).NotTo(HaveOccurred())
		}
		r.host.start = func(dir string) error {
			r.addRow("half-migrated")
			return errors.New("exit status 9")
		}
		c := receipt("0.2.0", 1)
		c.Manifest.FeatureLevel = contract.DataFeatureLevel
		c.Manifest.Data = &contract.DataSettings{Cache: []string{"images"}}
		_, e := r.rec.UpgradeReceipt(context.Background(), addon, staged{c})
		Expect(e).To(HaveOccurred())
		Expect(errors.Is(e, recovery.ErrNeedsRecovery)).To(BeFalse())
		info, e := os.Lstat(filepath.Join(r.root, "data", addon, "images"))
		Expect(e).NotTo(HaveOccurred())
		Expect(info.Mode() & os.ModeSymlink).To(BeZero())
		Expect(info.IsDir()).To(BeTrue())
		Expect(filepath.Join(r.root, "data", addon, "images", "secret")).NotTo(BeAnExistingFile())
		b, e := os.ReadFile(filepath.Join(outside, "secret"))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal("not the add-on's"))
	})

	It("refuses a backup whose recorded cache folder climbs out of the data", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(1)
		withCache(r)
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		dir := filepath.Join(r.root, "backups", addon, rc.ID)
		raw, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
		Expect(e).NotTo(HaveOccurred())
		var m map[string]any
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		m["cache"] = []string{"../../escape"}
		raw, e = json.Marshal(m)
		Expect(e).NotTo(HaveOccurred())
		Expect(os.Chmod(filepath.Join(dir, "manifest.json"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600)).To(Succeed())
		sum := sha256.Sum256(raw)
		Expect(os.WriteFile(filepath.Join(dir, "manifest.sha256"), []byte(hex.EncodeToString(sum[:])+"\n"), 0o600)).To(Succeed())
		_, e = r.rec.Verify(context.Background(), addon, rc.ID)
		Expect(errors.Is(e, recovery.ErrBackupCorrupt)).To(BeTrue(), "%v", e)
	})
})

var _ = Describe("The data of the Sandbox add-on", func() {
	It("backs up its guest images and restores them", func() {
		raw, e := os.ReadFile("../../../../addons/sandbox/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		manifest, e := contract.ParseManifest(raw)
		Expect(e).NotTo(HaveOccurred())

		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(1)
		r.host.set(func(i *recovery.Info) {
			i.Receipt.Manifest.FeatureLevel = manifest.FeatureLevel
			i.Receipt.Manifest.Data = manifest.Data
		})
		data := filepath.Join(r.root, "data", addon)
		kept := []string{"images/gvisor/abc/rootfs.tar.gz", "images/gvisor/abc/env.json", "images/kvm/abc/root.ext4", "images/kvm/abc/vmlinux", "images/vz/abc/root.ext4"}
		left := []string{"unpacked/gvisor/abc/rootfs/etc/os-release", "runsc/runsc", "kvm-bin/virtiofsd"}
		for _, f := range append(append([]string{}, kept...), left...) {
			Expect(os.MkdirAll(filepath.Dir(filepath.Join(data, f)), 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(data, f), []byte("content of "+f), 0o600)).To(Succeed())
		}
		rc, e := r.rec.Backup(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		// What a later version did to the images is undone by the restore.
		Expect(os.RemoveAll(filepath.Join(data, "images"))).To(Succeed())
		r.closeDBs()
		r.host.set(func(i *recovery.Info) { i.Running = false })
		_, e = r.rec.RestoreOp(context.Background(), r.admin(), "", addon, rc.ID, nil)
		Expect(e).NotTo(HaveOccurred())
		for _, f := range kept {
			b, e := os.ReadFile(filepath.Join(data, f))
			Expect(e).NotTo(HaveOccurred(), f)
			Expect(string(b)).To(Equal("content of "+f), f)
		}
		for _, f := range left {
			Expect(filepath.Join(data, f)).NotTo(BeAnExistingFile(), f)
		}
	})
})
