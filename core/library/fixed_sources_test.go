// SPDX-License-Identifier: MIT
package library

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"testing"
)

func TestFixedGalleryPolicies(t *testing.T) {
	index := catalog.VerificationPolicy{RequireSignature: true, Issuer: "issuer", IdentityRegex: "^shared$", SourceRepository: "https://code.invalid/o/r"}
	img := index
	img.SourceRepository += "-image"
	src := catalog.Source{ID: "fixture", Name: "Fixture", URL: "oci://registry.example/backends:1", Kind: catalog.KindBackend, Format: catalog.FormatGallery, Fixed: true, Enabled: true, Policy: index, ImagePolicy: &img}
	info := Info{ID: src.ID, Name: src.Name, URL: src.URL, Kind: src.Kind, Format: src.Format, Enabled: true, Fixed: true, Policy: &index, ImagePolicy: &img}
	_, back := ReconcileInfos([]Info{info}, nil, nil)
	if !FixedGalleryActive(src, nil, back) || back[0].ArtifactVerification.SourceRepository != index.SourceRepository || back[0].Verification.SourceRepository != img.SourceRepository {
		t.Fatalf("live reader lost a signer: %+v", back)
	}
	wrongReader := back[0]
	wrongReader.Library = true
	_, kept := ReconcileInfos([]Info{info}, nil, []config.Gallery{wrongReader})
	if len(kept) != 1 || !kept[0].Library || FixedGalleryActive(src, nil, kept) {
		t.Fatal("wrong reader with identical URL and signer reported ready or was replaced")
	}
	wrongReader.ArtifactVerification = nil
	wrongReader.Verification = nil
	_, kept = ReconcileInfos([]Info{info}, nil, []config.Gallery{wrongReader})
	if len(kept) != 1 || kept[0].ArtifactVerification != nil || kept[0].Verification != nil || !kept[0].Library {
		t.Fatal("changed conflicting operator reader configuration")
	}
	old := config.Gallery{Name: src.Name, URL: src.URL, Verification: &config.GalleryVerification{Issuer: "other", Identity: "operator"}}
	_, back = ReconcileInfos([]Info{info}, nil, []config.Gallery{old})
	if len(back) != 1 || !back[0].Equal(old) || FixedGalleryActive(src, nil, back) {
		t.Fatal("overwrote operator policy or reported ready")
	}
}
