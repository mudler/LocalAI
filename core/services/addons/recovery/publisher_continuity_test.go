// SPDX-License-Identifier: MIT
package recovery

import (
	"errors"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

func TestPublisherDataContinuity(t *testing.T) {
	prev := packages.PackageReceipt{Verification: packages.PublisherVerification, SourceID: "catalog", Manifest: contract.Manifest{ID: "sample"}, Publisher: &cosignverify.PublisherMatch{ProfileID: "profile-a", Issuer: "https://issuer.example", Identity: "release@example.org", Repository: "registry.example/team/pkg", Revision: 2}}
	backup := factsOf(Info{Receipt: prev})
	for _, tc := range []struct {
		name   string
		change func(*cosignverify.PublisherMatch)
		allow  bool
	}{
		{"new release under same authority", func(m *cosignverify.PublisherMatch) {
			m.Revision++
			m.Digest = "new"
			m.EvidenceDigest = "new signature"
		}, true},
		{"replacement profile", func(m *cosignverify.PublisherMatch) { m.ProfileID = "profile-b" }, false},
		{"child repository", func(m *cosignverify.PublisherMatch) { m.Repository += "/child" }, false},
		{"another signer", func(m *cosignverify.PublisherMatch) { m.Identity = "other@example.org" }, false},
		{"another issuer", func(m *cosignverify.PublisherMatch) { m.Issuer += "/other" }, false},
		{"incomplete old receipt", func(m *cosignverify.PublisherMatch) { m.Issuer = "" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := prev
			match := *prev.Publisher
			tc.change(&match)
			next.Publisher = &match
			for _, err := range []error{CheckCompatible(prev, next), checkRestoreCompatibility(backup, Info{Receipt: next, Installed: true}), checkRestoreCompatibility(backup, Info{Receipt: next})} {
				if tc.allow && err != nil || !tc.allow && !errors.Is(err, ErrIdentityChanged) {
					t.Fatalf("unexpected result: %v", err)
				}
			}
		})
	}
}
