//go:build linux

// SPDX-License-Identifier: MIT
package catalog_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("owner publication from a private index", func(privatePackage bool, retry string) {
	ctx := context.Background()
	actor := contract.Actor{UserID: "owner", Mode: "named-user"}
	revoked := false
	admin := func(_ context.Context, a contract.Actor) error {
		if revoked && a == actor {
			return addons.ErrForbidden
		}
		return nil
	}
	srv := httptest.NewServer(registry.New())
	DeferCleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	pub, err := signing.New()
	Expect(err).NotTo(HaveOccurred())
	priv, err := signing.New()
	Expect(err).NotTo(HaveOccurred())
	const identity = "builder@example.invalid"
	const issuer = "https://issuer.example"
	manifest, err := os.ReadFile("../../../../tests/addons/fixtures/packages/manifest.json")
	Expect(err).NotTo(HaveOccurred())
	img, err := bundles.Image(map[string][]byte{"manifest.json": manifest, "bin/sample": []byte("sample")})
	Expect(err).NotTo(HaveOccurred())
	ref, err := name.ParseReference(host + "/packages/sample:v1")
	Expect(err).NotTo(HaveOccurred())
	Expect(remote.Write(ref, img)).To(Succeed())
	digest, err := img.Digest()
	Expect(err).NotTo(HaveOccurred())
	artifact := "oci://" + ref.Name()
	signer := pub
	if privatePackage {
		signer = priv
	}
	catalog.SignArtifactForTest(signer, artifact, identity, "")
	var body bytes.Buffer
	Expect(catalog.WriteIndex(&body, []catalog.Release{{ID: "sample", Name: "Sample", Version: "1.2.3", OS: "linux", Arch: "amd64", Artifact: artifact, Digest: digest.String()}})).To(Succeed())
	url := catalog.PushLibraryForTest(srv.URL, "indexes/sample", catalog.LibraryArtifactType, body.String())
	catalog.SignArtifactForTest(priv, url, identity, "")
	dir, dirErr := filepath.EvalSymlinks(GinkgoT().TempDir())
	Expect(dirErr).NotTo(HaveOccurred())
	cfg := addons.OwnerConfig{InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "disk", Root: filepath.Join(dir, "owner")}
	s, err := catalog.NewSources(filepath.Join(dir, "sources.json"), admin, catalog.CredentialResolver{})
	Expect(err).NotTo(HaveOccurred())
	s.SetTestTrust(pub)
	c := catalog.Catalog{Sources: s, TargetOS: "linux", TargetArch: "amd64"}
	i := &packages.Installer{Root: filepath.Join(cfg.Root, "packages"), Catalog: c, SignatureTrust: pub, Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"}}
	m, err := addons.NewManager(ctx, cfg, c, i, admin)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(m.Close)
	DeferCleanup(func() {
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err == nil && info.IsDir() {
				_ = os.Chmod(path, 0700)
			}
			return nil
		})
	})
	raw, err := priv.TrustedRootJSON()
	Expect(err).NotTo(HaveOccurred())
	d := publishers.Draft{Label: "fixture", Identity: identity, Issuer: issuer, TrustedRoot: raw, Repositories: []string{host + "/indexes/sample", host + "/packages/sample"}}
	store := m.PublisherStore()
	rv, err := store.Preview(actor.UserID, d)
	Expect(err).NotTo(HaveOccurred())
	saved, err := store.Save(actor.UserID, publishers.Enrollment{Draft: d, ExpectedFingerprint: rv.Publisher.Fingerprint, ReviewToken: rv.ReviewToken})
	Expect(err).NotTo(HaveOccurred())
	Expect(s.Save(ctx, actor, catalog.Source{ID: "library", Name: "library", Enabled: true, URL: url, AllowLoopbackHTTP: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Identity: identity, Issuer: issuer}})).To(Succeed())
	_, err = s.Refresh(ctx, "library")
	Expect(err).NotTo(HaveOccurred())
	rel, err := c.Resolve(ctx, "library", "sample", "1.2.3")
	Expect(err).NotTo(HaveOccurred())
	idx := rel.IndexPublisher()
	Expect(idx.ProfileID).To(Equal(saved.Publisher.ID))
	preview, err := m.PreviewRelease(ctx, "library", "sample", "1.2.3")
	Expect(err).NotTo(HaveOccurred())
	Expect(preview.PublisherDecision).NotTo(BeEmpty())
	cmd := addons.LifecycleCommand{Action: "install", OperationID: "install", AddonID: "sample", SourceID: "library", Version: "1.2.3", Approval: &addons.HostApproval{Digest: preview.Digest, PublisherDecision: preview.PublisherDecision}}
	// Change eligibility after the initial publication check, while the sole
	// publisher lease is held. Neither an index-only dependency nor a combined
	// decision may skip the final source and named-caller checks.
	if retry == "caller" || retry == "source" {
		acquire := i.AcquirePublisher
		calls := 0
		i.AcquirePublisher = func(ctx context.Context, match cosignverify.PublisherMatch) (func(), error) {
			calls++
			if calls != 1 {
				return nil, fmt.Errorf("nested publisher lease")
			}
			unlock, e := acquire(ctx, match)
			if e != nil {
				return nil, e
			}
			if retry == "caller" {
				revoked = true
			} else if e = s.SetEnabled("library", false); e != nil {
				unlock()
				return nil, e
			}
			return unlock, nil
		}
		st, e := m.Submit(ctx, actor, cmd)
		Expect(calls).To(Equal(1))
		if retry == "caller" {
			Expect(e).To(MatchError(addons.ErrForbidden))
			Expect(st.FailureCode).To(Equal("forbidden"))
		} else {
			Expect(e).To(MatchError(packages.ErrPublisherPolicy))
			Expect(st.FailureCode).To(Equal("publisher_policy_changed"))
		}
		status, e := m.Status(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(status.Installed).To(BeFalse())
		return
	}
	if retry != "" {
		// Cancel an upgrade at candidate start, after rename. The retry has no
		// stage: it must use the sealed index match, never just the package signer.
		_, err = m.Submit(ctx, actor, cmd)
		Expect(err).NotTo(HaveOccurred())
		cmd.OperationID = "upgrade"
		cmd.Action = "upgrade"
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		run = addons.WithInstallProgress(run, func(p addons.InstallProgress) {
			if p.Phase == addons.InstallPhaseStarting {
				cancel()
			}
		})
		_, err = m.Submit(run, actor, cmd)
		Expect(err).To(MatchError(context.Canceled))
		if retry == "removed" {
			_, err = store.Remove(actor.UserID, saved.Publisher.ID, saved.Revision)
			Expect(err).NotTo(HaveOccurred())
		} else {
			// Invalidate the private row as on owner restart.
			s.SetIndexPublishers(store)
		}
		_, err = m.Submit(ctx, actor, cmd)
		if retry == "removed" {
			Expect(err).To(MatchError(packages.ErrPublisherPolicy))
		} else {
			Expect(err).NotTo(HaveOccurred())
		}
		st, err := m.Status(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		if retry == "removed" {
			Expect(st.Generation).To(Equal(uint64(1)))
		} else {
			Expect(st.Generation).To(Equal(uint64(2)))
			Expect(st.Generations[1].Receipt.IndexPublisher).To(Equal(&idx))
		}
		return
	}
	// Start a real writer when the owner takes the lease. A second reader is
	// a bug even if scheduling happens not to deadlock this run.
	acquire := i.AcquirePublisher
	removed := make(chan error, 1)
	calls := 0
	completedAtRelease := false
	i.AcquirePublisher = func(ctx context.Context, match cosignverify.PublisherMatch) (func(), error) {
		calls++
		if calls != 1 {
			return nil, fmt.Errorf("nested lease")
		}
		unlock, e := acquire(ctx, match)
		if e != nil {
			return nil, e
		}
		attempt := make(chan struct{})
		go func() {
			close(attempt)
			_, err := store.Remove(actor.UserID, saved.Publisher.ID, saved.Revision)
			removed <- err
		}()
		<-attempt
		return func() { completedAtRelease = m.OperationCompleted(cmd.OperationID); unlock() }, nil
	}
	_, err = m.Submit(ctx, actor, cmd)
	Expect(err).NotTo(HaveOccurred())
	Expect(calls).To(Equal(1))
	Expect(completedAtRelease).To(BeTrue())
	Eventually(removed).Should(Receive(BeNil()))
	st, err := m.Status(ctx, "sample")
	Expect(err).NotTo(HaveOccurred())
	rc := st.Generations[0].Receipt
	var disk packages.PackageReceipt
	data, err := os.ReadFile(filepath.Join(rc.Directory, "receipt.json"))
	Expect(err).NotTo(HaveOccurred())
	Expect(json.Unmarshal(data, &disk)).To(Succeed())
	Expect(disk.IndexPublisher).To(Equal(&idx))
	Expect(rc.IndexPublisher).To(Equal(&idx))
	Expect(disk.Publisher != nil).To(Equal(privatePackage))
	i.AcquirePublisher = acquire
	_, err = i.HoldPublisher(ctx, disk)
	Expect(err).To(MatchError(packages.ErrPublisherPolicy))
}, Entry("public package depends on the index alone", false, ""), Entry("private index and private package share one lease", true, ""), Entry("caller revoked for index-only", false, "caller"), Entry("caller revoked for combined trust", true, "caller"), Entry("source disabled for index-only", false, "source"), Entry("source disabled for combined trust", true, "source"), Entry("cold index reverified on retry", false, "current"), Entry("removed index refuses retry", false, "removed"))
