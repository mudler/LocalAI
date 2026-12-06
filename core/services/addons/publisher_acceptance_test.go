//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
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
		Expect(bundles.WritePublisherPair(ctx, bound, digestOnly, repo, bundles.Bundle{Authority: private, Signer: draft.Identity, Issuer: draft.Issuer, AddonID: "sample", Version: "1.2.3", Library: bundle.Library{ID: "fixture", URL: "https://registry.example/index.yaml"}, Files: map[string][]byte{"manifest.json": manifest, "bin/sample": []byte("#!/bin/sh\nexit 0\n")}})).To(Succeed())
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
		_, err := m.Submit(ctx, actor, cmd)
		Expect(err).To(MatchError(ErrOperationFailed))
		notInstalled()
	})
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
		Eventually(done).Should(Receive(MatchError(ErrOperationFailed)))
		notInstalled()
	})
})
