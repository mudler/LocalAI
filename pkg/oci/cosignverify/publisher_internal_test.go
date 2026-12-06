// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
)

type publisherRecords []PublisherProfile

func (p publisherRecords) LookupPublishers(context.Context, string) ([]PublisherProfile, error) {
	return p, nil
}
func TestPublisherImage(t *testing.T) {
	const repo = "registry.example/team/sample"
	a, err := signing.New()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := a.TrustedRootJSON()
	if err != nil {
		t.Fatal(err)
	}
	profile := PublisherProfile{ID: "id", Revision: 1, Issuer: "https://issuer.invalid", Identity: "builder@example.invalid", Repositories: []string{repo}, TrustedRootJSON: raw}
	_, digest := signedByCosignWithoutReferrersAPI(nil)
	signature, err := a.Bundle(digest[7:], profile.Identity, profile.Issuer)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := signedByCosignWithoutReferrersAPI(signature)
	pin := Policy{Issuer: profile.Issuer, Identity: profile.Identity}
	v, err := NewVerifier(pin, nil, inMemory(reg))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{repo, repo + "/child", "registry.example/team/sibling"} {
		m, err := v.VerifyPublisherImage(t.Context(), publisherRecords{profile}, r+"@"+digest)
		if r == repo {
			if err != nil || m.Digest != digest || m.ProfileID != "id" {
				t.Fatalf("match=%+v err=%v", m, err)
			}
		} else if !errors.Is(err, ErrRepositoryScope) {
			t.Errorf("%s: %v", r, err)
		}
	}
	if _, err = v.VerifyPublisherImage(t.Context(), publisherRecords{profile}, repo+":latest"); err == nil {
		t.Fatal("accepted mutable tag")
	}
	profile.Issuer = "https://other.invalid"
	if _, err = v.VerifyPublisherImage(t.Context(), publisherRecords{profile}, repo+"@"+digest); err == nil {
		t.Fatal("accepted wrong issuer")
	}
}
func TestRepositoryStatement(t *testing.T) {
	d := mustHash("sha256:" + strings.Repeat("a", 64))
	const repo = "registry.example/team/sample"
	b, err := RepositoryStatement(repo, d)
	if err != nil || string(b) != "localai-oci-repository/v1\n"+repo+"\n"+d.String()+"\n" {
		t.Fatalf("%q: %v", b, err)
	}
	for _, r := range []string{"sample", "team/sample", repo + ":latest", repo + "@" + d.String(), repo + "\n", repo + "/*", "registry.example", "registry.example/a/../sample"} {
		if _, err := RepositoryStatement(r, d); err == nil {
			t.Errorf("accepted %q", r)
		}
	}
}
