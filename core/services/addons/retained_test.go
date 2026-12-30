// SPDX-License-Identifier: MIT
package addons

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("retained data of uninstalled add-ons", func() {
	var (
		m    *Manager
		rec  *recovery.Recovery
		c    catalog.Catalog
		root string
	)
	submit := func(cmd LifecycleCommand) (OperationStatus, error) { return m.Submit(ctx, actor, cmd) }
	purge := func(scope recovery.PurgeScope) {
		GinkgoHelper()
		_, e := rec.Purge(ctx, actor, "sample", scope, "sample")
		Expect(e).NotTo(HaveOccurred())
	}
	// useOther makes the same library known under another ID, which is another
	// trusted identity, and returns the install of the add-on from it.
	useOther := func() func(op string) (OperationStatus, error) {
		GinkgoHelper()
		src, ok := c.Sources.Configured("test")
		Expect(ok).To(BeTrue())
		other := src
		src.Enabled = false
		Expect(c.Sources.Save(ctx, actor, src)).To(Succeed())
		other.ID, other.Name = "other", "Other"
		Expect(c.Sources.Save(ctx, actor, other)).To(Succeed())
		_, e := c.Sources.Refresh(ctx, "other")
		Expect(e).NotTo(HaveOccurred())
		return func(op string) (OperationStatus, error) {
			cmd := command(op, "install")
			cmd.SourceID = "other"
			return submit(cmd)
		}
	}
	BeforeEach(func() {
		cfg, cat, i := fixture()
		c, root = cat, cfg.Root
		m = open(cfg, cat, i)
		var e error
		rec, e = recovery.New(recovery.Config{Root: root, Host: m.RecoveryHost(), Policy: &upgradePolicy{}, Admin: admin})
		Expect(e).NotTo(HaveOccurred())
		m.SetRecovery(rec)
		_, e = submit(command("install", "install"))
		Expect(e).NotTo(HaveOccurred())
		dir := filepath.Join(root, "data", "sample")
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "retained"), []byte("data"), 0o600)).To(Succeed())
	})

	It("lists an add-on only once it is uninstalled, with its identity and size, for an administrator", func() {
		list, e := m.Retained(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty(), "the data of an installed add-on is on its own page")
		Expect(list).NotTo(BeNil(), "an empty list is [] on the wire")

		_, e = rec.Backup(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		_, e = submit(command("remove", "uninstall"))
		Expect(e).NotTo(HaveOccurred())
		list, e = m.Retained(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].ID).To(Equal("sample"))
		Expect(list[0].Title).NotTo(BeEmpty())
		Expect(list[0].Version).To(Equal("1.2.3"))
		Expect(list[0].SourceID).To(Equal("test"))
		Expect(list[0].HasData).To(BeTrue())
		Expect(list[0].Storage.Bytes).To(BeNumerically("==", 4))
		Expect(list[0].Backups).To(Equal(1))
		Expect(list[0].BackupBytes).To(BeNumerically(">", 0))

		_, e = m.Retained(ctx, contract.Actor{UserID: "other", CredentialID: "k", Mode: "named-user"})
		Expect(e).To(MatchError(ErrForbidden))
	})

	It("keeps an entry until everything retained is purged", func() {
		_, e := rec.Backup(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		_, e = submit(command("remove", "uninstall"))
		Expect(e).NotTo(HaveOccurred())
		Expect(os.MkdirAll(filepath.Join(root, "recovery", "sample", "previous-1"), 0o700)).To(Succeed())
		purge(recovery.PurgeScope{Data: true})
		list, e := m.Retained(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].HasData).To(BeFalse())
		Expect(list[0].Storage.Bytes).To(BeZero())
		Expect(list[0].Backups).To(Equal(1))
		Expect(list[0].PreviousCopies).To(Equal(1))
		purge(recovery.PurgeScope{Backups: true, RecoveryCopies: true})
		Expect(m.Retained(ctx, actor)).To(BeEmpty())
	})

	It("lists data the owner has no record of by its ID, and nothing that is no add-on", func() {
		for _, name := range []string{"orphan", ".restore-sample-1", "Not An ID"} {
			dir := filepath.Join(root, "data", name)
			Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o600)).To(Succeed())
		}
		Expect(os.MkdirAll(filepath.Join(root, "data", "empty"), 0o700)).To(Succeed())
		list, e := m.Retained(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].ID).To(Equal("orphan"))
		Expect(list[0].Title).To(Equal("orphan"))
		Expect(list[0].Version).To(BeEmpty())
	})

	// The identity check looks at the data directory only: a purge with the
	// scope data lifts it, and a backup that stays does not hold it.
	It("gives the add-on to another library once its data is purged, and not before", func() {
		_, e := rec.Backup(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		_, e = submit(command("remove", "uninstall"))
		Expect(e).NotTo(HaveOccurred())
		install := useOther()

		st, e := install("refused")
		Expect(e).To(MatchError(ErrOperationFailed))
		var cause *FailureCause
		Expect(errors.As(e, &cause)).To(BeTrue(), "the page must be able to say why")
		Expect(cause.Code).To(Equal(CauseIdentityChanged))
		Expect(st.FailureCode).To(Equal(CauseIdentityChanged))

		purge(recovery.PurgeScope{Backups: true, RecoveryCopies: true})
		_, e = install("still-refused")
		Expect(e).To(MatchError(ErrOperationFailed), "the data is what counts")

		purge(recovery.PurgeScope{Data: true})
		_, e = install("accepted")
		Expect(e).NotTo(HaveOccurred())
		Expect(m.Retained(ctx, actor)).To(BeEmpty())
	})

	It("does not count a backup alone as data of the previous library", func() {
		_, e := rec.Backup(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		_, e = submit(command("remove", "uninstall"))
		Expect(e).NotTo(HaveOccurred())
		purge(recovery.PurgeScope{Data: true})
		Expect(rec.List(ctx, "sample")).To(HaveLen(1))
		_, e = useOther()("accepted")
		Expect(e).NotTo(HaveOccurred())
	})
})
