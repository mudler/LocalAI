// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

func TestPublisherApprovalRequiresSameDecision(t *testing.T) {
	receipt := func() packages.PackageReceipt {
		return packages.PackageReceipt{Digest: "same", SourceID: "test", SourceURL: "https://library.example", Policy: &catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.example", Identity: "test@example.org"}, Publisher: &cosignverify.PublisherMatch{Digest: "same", EvidenceDigest: "evidence", ProfileID: "profile-a", Revision: 7, Repository: "registry.example/team/pkg"}}
	}
	r := receipt()
	a := HostApproval{Digest: r.Digest, PublisherDecision: publisherDecision(r)}
	if !approvalMatches(a, r) {
		t.Fatal("same decision refused")
	}
	for key, change := range map[string]func(*packages.PackageReceipt){
		"artifact":    func(r *packages.PackageReceipt) { r.Publisher.Digest = "other" },
		"profile":     func(r *packages.PackageReceipt) { r.Publisher.ProfileID = "replacement" },
		"revision":    func(r *packages.PackageReceipt) { r.Publisher.Revision++ },
		"evidence":    func(r *packages.PackageReceipt) { r.Publisher.EvidenceDigest = "new signature" },
		"repository":  func(r *packages.PackageReceipt) { r.Publisher.Repository += "/child" },
		"issuer pin":  func(r *packages.PackageReceipt) { r.Policy.Issuer += "/new" },
		"file pins":   func(r *packages.PackageReceipt) { r.PublisherFilePolicy = "changed" },
		"library":     func(r *packages.PackageReceipt) { r.SourceURL += "/other" },
		"public path": func(r *packages.PackageReceipt) { r.Publisher = nil },
	} {
		t.Run(key, func(t *testing.T) {
			r := receipt()
			change(&r)
			if approvalMatches(a, r) {
				t.Fatal("matched stale approval")
			}
		})
	}
	if approvalMatches(HostApproval{Digest: r.Digest, FromIndex: true}, r) {
		t.Fatal("index hint substituted for publisher decision")
	}
}

func TestSignedPreviewCannotReuseDigestOrIndexHint(t *testing.T) {
	var cache previewCache
	rel := catalog.Release{ID: "sample", Digest: "same", Policy: catalog.VerificationPolicy{RequireSignature: true}, HostOperations: &contract.HostOperations{}}
	decision := "old"
	revoked := errors.New("revoked")
	stage := func() (HostAccessRelease, error) {
		if decision == "" {
			return HostAccessRelease{}, revoked
		}
		return HostAccessRelease{PublisherDecision: decision, Digest: rel.Digest}, nil
	}
	for _, next := range []string{"old", "replacement", ""} {
		decision = next
		out, e := cache.preview(context.Background(), rel, stage)
		if next == "" {
			if !errors.Is(e, revoked) {
				t.Fatal(out, e)
			}
			continue
		}
		if e != nil || out.FromIndex || out.PublisherDecision != next || out.Digest != rel.Digest {
			t.Fatal(out, e)
		}
	}
}
