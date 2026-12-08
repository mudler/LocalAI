// SPDX-License-Identifier: MIT
package bundle_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/bundle"
	cv "github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
)

type profiles []cv.PublisherProfile

func (p profiles) LookupPublishers(context.Context, string) ([]cv.PublisherProfile, error) {
	return p, nil
}
func TestPublisherProof(t *testing.T) {
	const repo = "registry.example/team/sample"
	dir := t.TempDir()
	a, err := signing.New()
	if err != nil {
		t.Fatal(err)
	}
	fixture := bundles.Bundle{Authority: a, Signer: "builder@example.invalid", Issuer: "https://issuer.invalid", AddonID: "sample", Version: "1", Library: bundle.Library{ID: "fixture", URL: "https://registry.example/index.yaml"}, Files: map[string][]byte{"manifest.json": []byte("{}")}}
	pos, neg := filepath.Join(dir, "positive.zip"), filepath.Join(dir, "negative.zip")
	if err = bundles.WritePublisherPair(t.Context(), pos, neg, repo, fixture); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.Join(dir, "root.json")
	if err = bundles.WriteTrust(rootPath, a); err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	profile := cv.PublisherProfile{ID: "fixture", Revision: 7, Repositories: []string{repo}, Issuer: fixture.Issuer, Identity: fixture.Signer, TrustedRootJSON: root}
	pin := cv.Policy{Issuer: fixture.Issuer, Identity: fixture.Signer}
	lookup := profiles{profile}
	renamed := filepath.Join(dir, "renamed.zip")
	if err = os.Rename(pos, renamed); err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Open(renamed, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	m, err := b.VerifyPublisher(t.Context(), lookup, pin)
	if err != nil || m.Repository != repo || m.Digest != b.Descriptor().Digest || m.Revision != 7 {
		t.Fatalf("match=%+v err=%v", m, err)
	}
	// The descriptor hint and the digest alone are identical in the negative ZIP.
	n, err := bundle.Open(neg, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Descriptor() != b.Descriptor() {
		t.Fatal("fixtures do not match")
	}
	if _, err = n.VerifyPublisher(t.Context(), lookup, pin); !errors.Is(err, cv.ErrRepositoryBinding) {
		t.Fatalf("digest-only: %v", err)
	}
	for _, repository := range []string{repo + "/child", "registry.example/team/sibling"} {
		wrong := profile
		wrong.Repositories = []string{repository}
		other := profile
		other.Identity = "other@example.invalid"
		if _, err = b.VerifyPublisher(t.Context(), profiles{wrong, other}, pin); err == nil {
			t.Fatal("combined scope and identity from separate profiles")
		}
		if _, err = cv.VerifyPublisherFile(t.Context(), lookup, repository, b.Layout().Root().Digest, b.Signature(), pin); err == nil {
			t.Fatal("accepted substituted hint")
		}
	}
	d := b.Layout().Root().Digest
	d.Hex = strings.Repeat("a", 64)
	if _, err = cv.VerifyPublisherFile(t.Context(), lookup, repo, d, b.Signature(), pin); err == nil {
		t.Fatal("accepted wrong root digest")
	}
	pin.SourceRepository = "https://github.com/other/caller"
	if _, err = b.VerifyPublisher(t.Context(), lookup, pin); err == nil {
		t.Fatal("accepted mismatched source pin")
	}
}
