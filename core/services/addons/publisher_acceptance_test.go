//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("trusted publisher file acceptance", func() {
	const repo = "registry.example/team/sample"
	var bound, digestOnly string
	var draft publishers.Draft
	var m *Manager
	var start func()
	var sign func(string)
	BeforeEach(func() {
		manifest, err := os.ReadFile("../../../tests/addons/fixtures/packages/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		cfg, c, base := fixtureFor(manifest)
		// Keep the public branch offline and independent of the enrolled root.
		public, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		start = func() {
			i := &packages.Installer{Root: base.Root, Host: base.Host, Catalog: c, SignatureTrust: public}
			m = open(cfg, c, i)
			m.SetUploads(&uploads.Store{Root: filepath.Join(cfg.Root, "uploads")})
		}
		start()
		private, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		raw, err := private.TrustedRootJSON()
		Expect(err).NotTo(HaveOccurred())
		draft = publishers.Draft{Label: "sample builder", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid", TrustedRoot: raw, Repositories: []string{repo}}
		dir := GinkgoT().TempDir()
		bound = filepath.Join(dir, "renamed.zip")
		digestOnly = filepath.Join(dir, "digest-only.zip")
		sign = func(version string) {
			GinkgoHelper()
			Expect(bundles.WritePublisherPair(ctx, bound, digestOnly, repo, bundles.Bundle{Authority: private, Signer: draft.Identity, Issuer: draft.Issuer, AddonID: "sample", Version: version, Library: bundle.Library{ID: "fixture", URL: "https://registry.example/index.yaml"}, Files: map[string][]byte{"manifest.json": bytes.Replace(manifest, []byte("1.2.3"), []byte(version), 1), "bin/sample": []byte("#!/bin/sh\nexit 0\n")}})).To(Succeed())
		}
		sign("1.2.3")
	})
	enroll := func() publishers.Review {
		GinkgoHelper()
		s := m.PublisherStore()
		Expect(s).NotTo(BeNil())
		review, err := s.Preview(actor.UserID, draft)
		Expect(err).NotTo(HaveOccurred())
		saved, err := s.Save(actor.UserID, publishers.Enrollment{Draft: draft, ReviewToken: review.ReviewToken, ExpectedFingerprint: fmt.Sprintf("%x", sha256.Sum256(draft.TrustedRoot))})
		Expect(err).NotTo(HaveOccurred())
		return saved
	}
	remove := func(saved publishers.Review) uint64 {
		GinkgoHelper()
		rev, err := m.PublisherStore().Remove(actor.UserID, saved.Publisher.ID, saved.Revision)
		Expect(err).NotTo(HaveOccurred())
		return rev
	}
	upload := func(path string) (FileView, error) {
		GinkgoHelper()
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		id, _, err := m.FileBegin(ctx, actor, filepath.Base(path))
		Expect(err).NotTo(HaveOccurred())
		Expect(m.FileChunk(ctx, actor, id, 0, data)).To(Succeed())
		return m.FileFinish(ctx, actor, id)
	}
	preview := func() LifecycleCommand {
		GinkgoHelper()
		v, err := upload(bound)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Signed).To(BeTrue())
		rel, err := m.PreviewRelease(WithFileOwner(ctx, actor.UserID), zipformat.SourceID, "sample", v.FileID)
		Expect(err).NotTo(HaveOccurred())
		return LifecycleCommand{OperationID: "publisher-install", AddonID: "sample", Action: "install", SourceID: zipformat.SourceID, Version: v.FileID, Approval: &HostApproval{PublisherDecision: rel.PublisherDecision, Digest: rel.Digest, ReviewedSigner: rel.Signer, ReviewedSourceID: rel.SignedSourceID, ReviewedSourceFingerprint: rel.SourceFingerprint}}
	}
	notInstalled := func() {
		GinkgoHelper()
		st, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Installed).To(BeFalse())
		Expect(st.Generations).To(BeEmpty())
		published, err := filepath.Glob(filepath.Join(m.installer.Root, "package-*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(published).To(BeEmpty())
	}
	It("installs with a scoped receipt and preserves the generation after removal and restart", func() {
		saved := enroll()
		cmd := preview()
		_, err := m.Submit(ctx, actor, cmd)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Close()).To(Succeed())
		start()
		snap, err := m.PublisherStore().Snapshot()
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Profiles).To(Equal([]publishers.Profile{{Publisher: saved.Publisher, TrustedRoot: draft.TrustedRoot}}))
		rev := remove(saved)
		Expect(m.Close()).To(Succeed())
		start()
		snap, err = m.PublisherStore().Snapshot()
		Expect(err).NotTo(HaveOccurred())
		Expect(snap.Profiles).To(BeEmpty())
		Expect(snap.Revision).To(Equal(rev))
		st, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Installed).To(BeTrue())
		Expect(st.Generations).To(HaveLen(1))
		rc := st.Generations[0].Receipt
		Expect(rc.Digest).To(Equal(cmd.Approval.Digest))
		Expect(rc.Verification).To(Equal(packages.PublisherVerification))
		Expect(rc.Publisher).NotTo(BeNil())
		Expect(rc.Publisher.ProfileID).To(Equal(saved.Publisher.ID))
		Expect(rc.Publisher.Repository).To(Equal(repo))
		Expect(rc.Publisher.Revision).To(Equal(saved.Revision))
		Expect(filepath.Join(rc.Directory, "receipt.json")).To(BeAnExistingFile())
	})
	DescribeTable("refuses an upload without applicable signed repository evidence", func(scope string, missing bool) {
		draft.Repositories = []string{scope}
		enroll()
		path := bound
		if missing {
			path = digestOnly
		}
		_, err := upload(path)
		var refusal *packages.FileError
		Expect(err).To(HaveOccurred())
		Expect(err).To(BeAssignableToTypeOf(refusal))
		code := "publisher_repository_scope"
		if missing {
			code = "publisher_repository_binding"
		}
		Expect(err.(*packages.FileError).Code).To(Equal(code))
		notInstalled()
	}, Entry("profile covers only a sibling", "registry.example/team/other", false), Entry("same layout signed only over the digest", repo, true))
	It("rejects a pending review after replacement with the same root and scope", func() {
		saved := enroll()
		cmd := preview()
		remove(saved)
		replacement := enroll()
		Expect(replacement.Publisher.ID).NotTo(Equal(saved.Publisher.ID))
		fresh, err := m.PreviewRelease(WithFileOwner(ctx, actor.UserID), zipformat.SourceID, "sample", cmd.Version)
		Expect(err).NotTo(HaveOccurred())
		Expect(fresh.Digest).To(Equal(cmd.Approval.Digest))
		Expect(fresh.PublisherDecision).NotTo(Equal(cmd.Approval.PublisherDecision))
		status, err := m.Submit(ctx, actor, cmd)
		Expect(err).To(HaveOccurred())
		Expect(status.FailureCode).To(Equal("approval_stale"))
		notInstalled()
	})
	It("refuses the reviewed command after removal", func() {
		saved := enroll()
		cmd := preview()
		remove(saved)
		st, err := m.Submit(ctx, actor, cmd)
		const code = "publisher_unrecognized"
		var refusal *FailureCause
		Expect(errors.As(err, &refusal)).To(BeTrue())
		Expect(refusal.Code).To(Equal(code))
		Expect(st.FailureCode).To(Equal(code))
		Expect(m.Close()).To(Succeed())
		start()
		st, err = m.OperationStatus(ctx, actor, cmd.OperationID)
		Expect(err).NotTo(HaveOccurred())
		Expect(st.FailureCode).To(Equal(code))
		_, err = m.Submit(ctx, actor, cmd)
		Expect(errors.As(err, &refusal)).To(BeTrue())
		Expect(refusal.Code).To(Equal(code))
		notInstalled()
	})
	DescribeTable("refuses after rename when final publication eligibility changes", func(withRecovery, revoke bool) {
		enroll()
		cmd := preview()
		dataPath := filepath.Join(m.config.Root, "data", "sample", "retained")
		if withRecovery {
			_, err := m.Submit(ctx, actor, cmd)
			Expect(err).NotTo(HaveOccurred())
			sign("1.2.4")
			cmd = preview()
			cmd.Action = "upgrade"
			cmd.OperationID = "publisher-upgrade"
			Expect(os.MkdirAll(filepath.Dir(dataPath), 0700)).To(Succeed())
			Expect(os.WriteFile(dataPath, []byte("original"), 0600)).To(Succeed())
			rec, err := recovery.New(recovery.Config{Root: m.config.Root, Host: m.RecoveryHost(), Policy: &upgradePolicy{}, Admin: admin})
			Expect(err).NotTo(HaveOccurred())
			m.SetRecovery(rec)
		}
		// Prepared is durable but not current. A recovery candidate has already
		// run at this point, and the previous generation still owns the data.
		changed := false
		originalAdmin := m.admin
		m.boundary = func(phase string) error {
			if phase != string(lifecyclePrepared) {
				return nil
			}
			changed = true
			if withRecovery {
				if err := os.WriteFile(dataPath, []byte("candidate data"), 0600); err != nil {
					return err
				}
			}
			if revoke {
				m.admin = func(_ context.Context, a contract.Actor) error { Expect(a).To(Equal(actor)); return ErrForbidden }
				return nil
			}
			return m.catalog.Sources.Save(ctx, actor, catalog.Source{ID: "fixture", Name: "changed", URL: "https://other.invalid/library", Enabled: true})
		}
		st, err := m.Submit(ctx, actor, cmd)
		m.admin = originalAdmin
		m.boundary = nil
		Expect(changed).To(BeTrue())
		if revoke {
			Expect(err).To(MatchError(ErrForbidden))
			Expect(st.FailureCode).To(Equal("forbidden"))
		} else {
			Expect(err).To(MatchError(packages.ErrPublisherPolicy))
			Expect(st.FailureCode).To(Equal("publisher_policy_changed"))
		}
		Expect(st.Phase).To(Equal(string(lifecycleFailed)))
		Expect(m.journal.Operations[cmd.OperationID].Next).To(BeNil())
		if withRecovery {
			current, err := m.Status(ctx, "sample")
			Expect(err).NotTo(HaveOccurred())
			Expect(current.Generation).To(Equal(uint64(1)))
			Expect(current.Generations).To(HaveLen(1))
			Expect(os.ReadFile(dataPath)).To(Equal([]byte("original")))
			dirs, err := filepath.Glob(filepath.Join(m.installer.Root, "package-*"))
			Expect(err).NotTo(HaveOccurred())
			Expect(dirs).To(HaveLen(1))
		} else {
			notInstalled()
		}
		Expect(m.Close()).To(Succeed())
		start()
		Expect(m.Reconcile(ctx)).To(Succeed())
		current, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(current.Installed).To(Equal(withRecovery))
		Expect(m.journal.Operations[cmd.OperationID].Status.Phase).To(Equal(string(lifecycleFailed)))
	}, Entry("ordinary source edit", false, false), Entry("ordinary caller revocation", false, true), Entry("recovery source edit", true, false), Entry("recovery caller revocation", true, true))
	DescribeTable("holds the owner lease after rename until durable publication", func(withRecovery bool) {
		saved := enroll()
		cmd := preview()
		if withRecovery {
			_, err := m.Submit(ctx, actor, cmd)
			Expect(err).NotTo(HaveOccurred())
			sign("1.2.4")
			cmd = preview()
			cmd.Action = "upgrade"
			cmd.OperationID = "publisher-upgrade"
			dir := filepath.Join(m.config.Root, "data", "sample")
			Expect(os.MkdirAll(dir, 0700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "retained"), []byte("sample data"), 0600)).To(Succeed())
			rec, err := recovery.New(recovery.Config{Root: m.config.Root, Host: m.RecoveryHost(), Policy: &upgradePolicy{}, Admin: admin})
			Expect(err).NotTo(HaveOccurred())
			m.SetRecovery(rec)
		}
		// Observe the real lease (not a fake mutex). This makes early release a
		// deterministic failure even when the writer goroutine is scheduled late.
		acquire := m.installer.AcquirePublisher
		var held atomic.Bool
		m.installer.AcquirePublisher = func(ctx context.Context, match cosignverify.PublisherMatch) (func(), error) {
			release, err := acquire(ctx, match)
			if err != nil {
				return nil, err
			}
			held.Store(true)
			return func() { held.Store(false); release() }, nil
		}
		entered, attempt := make(chan struct{}), make(chan struct{})
		removed := make(chan error, 1)
		run, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		go func() {
			select {
			case <-entered:
			case <-run.Done():
				return
			}
			close(attempt)
			_, err := m.PublisherStore().Remove(actor.UserID, saved.Publisher.ID, saved.Revision)
			removed <- err
		}()
		m.boundary = func(phase string) error {
			switch phase {
			case "published":
				close(entered)
				<-attempt
				fallthrough
			case string(lifecyclePrepared), string(lifecycleApplied), string(lifecycleCompleted):
				if !held.Load() {
					return fmt.Errorf("publisher lease released before %s", phase)
				}
			}
			return nil
		}
		st, err := m.Submit(run, actor, cmd)
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Phase).To(Equal(string(lifecycleCompleted)))
		Eventually(removed).Should(Receive(BeNil()))
		Expect(held.Load()).To(BeFalse())
	}, Entry("ordinary install", false), Entry("upgrade with retained data", true))
	DescribeTable("rechecks the sealed generation on a canceled upgrade retry", func(revoke bool) {
		saved := enroll()
		_, err := m.Submit(ctx, actor, preview())
		Expect(err).NotTo(HaveOccurred())
		sign("1.2.4")
		cmd := preview()
		cmd.Action = "upgrade"
		cmd.OperationID = "resume-upgrade"
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		run = WithInstallProgress(run, func(p InstallProgress) {
			if p.Phase == InstallPhaseStarting {
				cancel()
			}
		})
		_, err = m.Submit(run, actor, cmd)
		Expect(err).To(MatchError(context.Canceled))
		Expect(m.canceled).To(HaveKey(cmd.OperationID))
		if revoke {
			remove(saved)
		}
		_, err = m.Submit(ctx, actor, cmd)
		if revoke {
			Expect(err).To(MatchError(packages.ErrPublisherPolicy))
		} else {
			Expect(err).NotTo(HaveOccurred())
		}
		st, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		if revoke {
			Expect(st.Generation).To(Equal(uint64(1)))
		} else {
			Expect(st.Generation).To(Equal(uint64(2)))
		}
	}, Entry("still authorized", false), Entry("publisher removed", true))
	DescribeTable("revalidates prepared publisher work after a restart", func(change string) {
		saved := enroll()
		cmd := preview()
		crash := errors.New("interrupt after preparing")
		m.boundary = func(phase string) error {
			if phase == string(lifecyclePrepared) {
				return crash
			}
			return nil
		}
		_, err := m.Submit(ctx, actor, cmd)
		Expect(err).To(MatchError(crash))
		Expect(m.Close()).To(Succeed())
		start()
		switch change {
		case "remove":
			remove(saved)
		case "caller":
			m.admin = func(context.Context, contract.Actor) error { return ErrForbidden }
		case "source":
			Expect(m.catalog.Sources.Save(ctx, actor, catalog.Source{ID: "fixture", Name: "different library", URL: "https://other.invalid/index.yaml", Enabled: true})).To(Succeed())
		case "receipt":
			r, _ := currentReceipt(*m.journal.Operations[cmd.OperationID].Next)
			path := filepath.Join(r.Directory, "receipt.json")
			Expect(os.Chmod(path, 0600)).To(Succeed())
			Expect(os.WriteFile(path, []byte("{}"), 0600)).To(Succeed())
		}
		Expect(m.Reconcile(ctx)).To(Succeed())
		st, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Installed).To(Equal(change == "none"))
		if change != "none" {
			Expect(st.Generations).To(BeEmpty())
			Expect(m.journal.Operations[cmd.OperationID].Status.Phase).To(Equal(string(lifecycleFailed)))
		}
	}, Entry("current reviewed work", "none"), Entry("publisher removed", "remove"), Entry("admin lost access", "caller"), Entry("library changed", "source"), Entry("sealed receipt differs", "receipt"))
	It("refuses publication when removal wins after install has staged verified bytes", func() {
		saved := enroll()
		cmd := preview()
		ready := make(chan struct{})
		run, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		resume := make(chan struct{})
		run = WithInstallProgress(run, func(p InstallProgress) {
			if p.Phase == InstallPhaseCommitting {
				close(ready)
				select {
				case <-resume:
				case <-run.Done():
				}
			}
		})
		done := make(chan error, 1)
		go func() { _, err := m.Submit(run, actor, cmd); done <- err }()
		select {
		case <-ready:
		case err := <-done:
			Fail(fmt.Sprintf("install exited before commit: %v", err))
		case <-run.Done():
			Fail("install did not reach commit")
		}
		remove(saved)
		close(resume)
		Eventually(done).Should(Receive(MatchError(packages.ErrPublisherPolicy)))
		Expect(m.journal.Operations[cmd.OperationID].Status.FailureCode).To(Equal("publisher_policy_changed"))
		notInstalled()
	})
})
