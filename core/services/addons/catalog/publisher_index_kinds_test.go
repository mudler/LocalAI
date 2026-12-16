// SPDX-License-Identifier: MIT
package catalog_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/mudler/LocalAI/core/services/addons/backendlib"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("mixed OCI library index visibility follows its verification path", func(private bool) {
	ctx := context.Background()
	actor := contract.Actor{UserID: "admin", Mode: "named-user"}
	s, err := catalog.NewSources(filepath.Join(GinkgoT().TempDir(), "sources.json"), func(context.Context, contract.Actor) error { return nil }, catalog.CredentialResolver{})
	Expect(err).NotTo(HaveOccurred())
	public, err := signing.New()
	Expect(err).NotTo(HaveOccurred())
	s.SetTestTrust(public)
	custom, err := signing.New()
	Expect(err).NotTo(HaveOccurred())
	srv := httptest.NewServer(registry.New())
	DeferCleanup(srv.Close)
	const path = "indexes/mixed"
	const issuer = "https://issuer.example"
	const signer = "release@example.invalid"
	raw, err := custom.TrustedRootJSON()
	Expect(err).NotTo(HaveOccurred())
	draft := publishers.Draft{Label: "fixture", Issuer: issuer, Identity: signer, TrustedRoot: raw, Repositories: []string{strings.TrimPrefix(srv.URL, "http://") + "/" + path}}
	store, err := publishers.Open(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(store.Close)
	review, err := store.Preview(actor.UserID, draft)
	Expect(err).NotTo(HaveOccurred())
	_, err = store.Save(actor.UserID, publishers.Enrollment{Draft: draft, ReviewToken: review.ReviewToken, ExpectedFingerprint: review.Publisher.Fingerprint})
	Expect(err).NotTo(HaveOccurred())
	s.SetIndexPublishers(store)
	addon := catalog.Release{ID: "sample", Name: "Sample", Version: "1.2.3", OS: "linux", Arch: "amd64", Artifact: "oci://registry.example/team/sample", Digest: "sha256:" + strings.Repeat("a", 64)}
	backend := addon
	backend.Kind = catalog.KindBackend
	backend.ID = "worker"
	backend.Artifact = "oci://registry.example/team/worker"
	body, err := catalog.EncodeIndex([]catalog.Release{addon, backend})
	Expect(err).NotTo(HaveOccurred())
	url := catalog.PushLibraryForTest(srv.URL, path, catalog.LibraryArtifactType, string(body))
	authority := public
	if private {
		authority = custom
	}
	catalog.SignArtifactForTest(authority, url, signer, "")
	src := catalog.Source{ID: "library", Name: "Library", URL: url, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}}
	Expect(s.Save(ctx, actor, src)).To(Succeed())
	result, err := s.Refresh(ctx, src.ID)
	Expect(err).NotTo(HaveOccurred())
	c := catalog.Catalog{Sources: s, TargetOS: "linux", TargetArch: "amd64"}
	a, err := c.Resolve(ctx, src.ID, addon.ID, addon.Version)
	Expect(err).NotTo(HaveOccurred())
	Expect(a.IndexPublisher().ProfileID != "").To(Equal(private))
	all, err := c.Search(ctx, catalog.Query{Kind: catalog.QueryAllKinds})
	Expect(err).NotTo(HaveOccurred())
	list, err := c.Search(ctx, catalog.Query{Kind: catalog.KindBackend, SourceID: src.ID})
	Expect(err).NotTo(HaveOccurred())
	updates, err := c.KindReleases(ctx, catalog.KindBackend, src.ID, backend.ID)
	Expect(err).NotTo(HaveOccurred())
	_, resolveErr := c.ResolveKind(ctx, catalog.KindBackend, src.ID, backend.ID, backend.Version)
	plan, planErr := (&backendlib.Installer{Catalog: c}).Resolve(ctx, src.ID, backend.ID, backend.Version, "")
	if private {
		Expect(result.Count).To(Equal(1))
		Expect(result.SkippedKinds).To(ConsistOf("backend"))
		Expect(all.Releases).To(ConsistOf(HaveField("ID", addon.ID)))
		Expect(list.Releases).To(BeEmpty())
		Expect(updates).To(BeEmpty())
		Expect(resolveErr).To(MatchError(catalog.ErrNotFound))
		Expect(planErr).To(MatchError(catalog.ErrNotFound))
		Expect(plan).To(BeZero())
	} else {
		Expect(result.Count).To(Equal(2))
		Expect(result.Skipped).To(BeZero())
		Expect(all.Total).To(Equal(2))
		Expect(list.Releases).To(ConsistOf(HaveField("ID", backend.ID)))
		Expect(updates).To(HaveLen(1))
		Expect(resolveErr).NotTo(HaveOccurred())
		Expect(planErr).NotTo(HaveOccurred())
		Expect(plan.URI).To(HaveSuffix("@" + backend.Digest))
	}
}, Entry("only add-ons from private trust", true), Entry("add-ons and backends under independent public trust", false))
