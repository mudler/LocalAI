// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable recovery", func() {
	ctx := context.Background()
	request := func() recovery.PortableRequest {
		return recovery.PortableRequest{IDs: []string{addon}, Passphrase: "a long test passphrase"}
	}
	It("transfers WAL rows, files and ownership to a fresh owner exactly once", func() {
		src := newRig(policy.ModeNamedUser, "alice")
		dst := newRig(policy.ModeNamedUser, "bob")
		src.seed(3)
		key := src.register("alice")
		q := request()
		export, err := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(err).NotTo(HaveOccurred())
		Expect(export.Archive).NotTo(ContainSubstring("alice"))
		Expect(src.host.info.Running).To(BeTrue())
		q.Archive = export.Archive
		preview, err := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(err).NotTo(HaveOccurred())
		Expect(preview.Users).To(ContainElement("alice"))
		Expect(preview.Blockers).NotTo(BeEmpty())
		q.RestoreID = preview.RestoreID
		_, err = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(err).To(HaveOccurred())
		q.Users = map[string]string{"alice": "bob"}
		_, err = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(err).NotTo(HaveOccurred())
		Expect(dst.rowsIn(dst.dbPath())).To(Equal(3))
		receipt, err := os.ReadFile(filepath.Join(dst.root, "portable", "done-"+q.RestoreID+".json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(receipt)).NotTo(ContainSubstring(`"Prior"`))
		state, err := dst.port.Export(ctx, addon)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(state.Policy)).To(ContainSubstring(key.ResourceID))
		Expect(string(state.Policy)).To(ContainSubstring("bob"))
		Expect(filepath.Join(dst.host.data, "exports", "scratch.csv")).NotTo(BeAnExistingFile())
		dst.addRow("edit")
		dst.newRecovery()
		Expect(dst.rec.Reconcile(ctx)).To(Succeed())
		_, err = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(err).NotTo(HaveOccurred())
		Expect(dst.rowsIn(dst.dbPath())).To(Equal(4))
	})
	It("rejects bad archives, revoked mappings and incompatible packages before writes and rolls back an interrupted swap", func() {
		src := newRig(policy.ModeNamedUser, "alice")
		dst := newRig(policy.ModeNamedUser, "bob")
		src.seed(2)
		src.register("alice")
		dst.seed(1)
		dst.closeDBs()
		q := request()
		out, e := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(e).NotTo(HaveOccurred())
		q.Archive = out.Archive
		q.Passphrase += "!"
		_, e = dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).To(HaveOccurred())
		q.Passphrase = request().Passphrase
		q.Archive[20] ^= 1
		_, e = dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).To(HaveOccurred())
		q.Archive[20] ^= 1
		q.Users = map[string]string{"alice": "bob"}
		p, e := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).NotTo(HaveOccurred())
		Expect(p.Conflicts).NotTo(BeEmpty())
		q.RestoreID = p.RestoreID
		restore := func() error { _, err := dst.rec.Portable(ctx, dst.admin(), "restore", q); return err }
		Expect(restore()).To(HaveOccurred())
		q.Replace = true
		dst.accounts.gone["bob"] = true
		Expect(restore()).To(HaveOccurred())
		delete(dst.accounts.gone, "bob")
		dst.host.info.Receipt.Manifest.Version = "0.0.1"
		Expect(restore()).To(HaveOccurred())
		dst.host.info.Receipt.Manifest.Version = "0.1.0"
		dst.rec.SetFailpoint(func(phase string) error {
			if phase == "restore-swap-mid" {
				return errors.New("interrupt")
			}
			return nil
		})
		Expect(restore()).To(HaveOccurred())
		Expect(dst.rowsIn(dst.dbPath())).To(Equal(1))
		dst.rec.SetFailpoint(nil)
		Expect(restore()).To(Succeed())
		Expect(dst.rowsIn(dst.dbPath())).To(Equal(2))
	})
	It("fences an interrupted rollback and recovers the exact owner after restart during an account outage", func() {
		src := newRig(policy.ModeNamedUser, "a")
		dst := newRig(policy.ModeNamedUser, "b", "original")
		src.seed(2)
		src.register("a")
		dst.seed(1)
		dst.closeDBs()
		dst.register("original")
		before, e := dst.port.Export(ctx, addon)
		Expect(e).NotTo(HaveOccurred())
		q := request()
		out, e := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(e).NotTo(HaveOccurred())
		q.Archive = out.Archive
		q.Users = map[string]string{"a": "b"}
		q.Replace = true
		view, e := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).NotTo(HaveOccurred())
		q.RestoreID = view.RestoreID
		dst.rec.SetFailpoint(func(phase string) error {
			if phase == "portable-before-commit" || phase == "portable-before-rollback" {
				dst.accounts.gone["original"] = true
				return errors.New("interrupted")
			}
			return nil
		})
		_, e = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(e).To(HaveOccurred())
		Expect(dst.rec.Blocked(addon)).To(BeTrue())
		Expect(dst.host.info.Running).To(BeFalse())
		_, e = dst.rec.Purge(ctx, dst.admin(), addon, recovery.PurgeScope{RecoveryCopies: true}, addon)
		Expect(e).To(MatchError(recovery.ErrNeedsRecovery))
		_, e = dst.rec.Backup(ctx, addon)
		Expect(e).To(MatchError(recovery.ErrNeedsRecovery))
		dst.newRecovery()
		Expect(dst.rec.Reconcile(ctx)).To(Succeed())
		after, e := dst.port.Export(ctx, addon)
		Expect(e).NotTo(HaveOccurred())
		Expect(after.Policy).To(MatchJSON(before.Policy))
		Expect(dst.rowsIn(dst.dbPath())).To(Equal(1))
		Expect(dst.rec.Blocked(addon)).To(BeFalse())
	})
	It("never stages plaintext provider settings on export or preview", func() {
		src := newRig(policy.ModeNamedUser, "a")
		dst := newRig(policy.ModeNamedUser, "b")
		Expect(os.MkdirAll(src.host.data, 0700)).To(Succeed())
		const settings = `{"keys":{"provider":"test-only-key"}}`
		Expect(os.WriteFile(filepath.Join(src.host.data, "settings.json"), []byte(settings), 0600)).To(Succeed())
		inspect := func(r *rig) func(string) error {
			return func(phase string) error {
				if phase != "portable-stage" {
					return nil
				}
				return filepath.WalkDir(r.root, func(file string, d os.DirEntry, e error) error {
					if e == nil && d.Name() == "settings.json" && file != filepath.Join(src.host.data, "settings.json") {
						return errors.New("plaintext settings in staging")
					}
					return e
				})
			}
		}
		src.rec.SetFailpoint(inspect(src))
		dst.rec.SetFailpoint(inspect(dst))
		q := request()
		out, e := src.rec.Portable(ctx, src.admin(), "export", q)
		Expect(e).NotTo(HaveOccurred())
		Expect(string(out.Archive)).NotTo(ContainSubstring("test-only-key"))
		q.Archive = out.Archive
		preview, e := dst.rec.Portable(ctx, dst.admin(), "preview", q)
		Expect(e).NotTo(HaveOccurred())
		q.RestoreID = preview.RestoreID
		_, e = dst.rec.Portable(ctx, dst.admin(), "restore", q)
		Expect(e).NotTo(HaveOccurred())
		got, e := os.ReadFile(filepath.Join(dst.host.data, "settings.json"))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(got)).To(Equal(settings))
	})
	It("blocks connector packages on split deployments before quiescing", func() {
		src := newRig(policy.ModeNamedUser, "a")
		src.host.info.Receipt.Manifest.Capabilities.Connector = &contract.ConnectorCapability{}
		rec, e := recovery.New(recovery.Config{Root: src.root, Host: src.host, Admin: func(_ context.Context, a contract.Actor) error { return adminOnly(a) }, Policy: src.port, SplitConnectors: true})
		Expect(e).NotTo(HaveOccurred())
		out, e := rec.Portable(ctx, src.admin(), "inventory", request())
		Expect(e).NotTo(HaveOccurred())
		Expect(out.Blockers).NotTo(BeEmpty())
		_, e = rec.Portable(ctx, src.admin(), "export", request())
		Expect(e).To(HaveOccurred())
		Expect(src.host.resumes).To(BeZero())
	})
	It("resumes the source even when capture fails", func() {
		src := newRig(policy.ModeNamedUser, "alice")
		src.seed(1)
		src.rec.SetFailpoint(func(string) error { return errors.New("disk full") })
		_, e := src.rec.Portable(ctx, src.admin(), "export", request())
		Expect(e).To(HaveOccurred())
		Expect(src.host.info.Running).To(BeTrue())
		_, e = os.Stat(src.dbPath())
		Expect(e).NotTo(HaveOccurred())
	})
})
