// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"encoding/json"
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

// A lookup returning every record is deliberate: pre-filtering by an owner
// store is not a security boundary, and log keys must never be pooled.
func TestPublisherEvidenceIsolation(t *testing.T) {
	const repo = "registry.example/team/sample"
	digest := mustHash("sha256:" + strings.Repeat("a", 64))
	a, e := signing.New()
	if e != nil {
		t.Fatal(e)
	}
	other, e := signing.New()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := a.TrustedRootJSON()
	if e != nil {
		t.Fatal(e)
	}
	otherRoot, e := other.TrustedRootJSON()
	if e != nil {
		t.Fatal(e)
	}
	p := PublisherProfile{ID: "id", Revision: 1, Issuer: "https://issuer.invalid", Identity: "builder@example.invalid", Repositories: []string{repo}, TrustedRootJSON: raw}
	signed, e := a.Bundle(digest.Hex, p.Identity, p.Issuer)
	if e != nil {
		t.Fatal(e)
	}
	edit := func(raw []byte, change func(map[string]any)) []byte {
		t.Helper()
		var d map[string]any
		if e := json.Unmarshal(raw, &d); e != nil {
			t.Fatal(e)
		}
		change(d)
		b, e := json.Marshal(d)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	foreign := p
	foreign.ID = "other"
	foreign.TrustedRootJSON = otherRoot
	var foreignDoc map[string]any
	if e = json.Unmarshal(otherRoot, &foreignDoc); e != nil {
		t.Fatal(e)
	}
	mixed := p
	mixed.TrustedRootJSON = edit(raw, func(doc map[string]any) { doc["tlogs"] = foreignDoc["tlogs"] })
	badSig := func(d map[string]any) { d["messageSignature"].(map[string]any)["signature"] = "AAAA" }
	missing := func(d map[string]any) { d["verificationMaterial"].(map[string]any)["tlogEntries"] = []any{} }
	for _, tc := range []struct {
		name     string
		profiles publisherRecords
		raw      []byte
		want     error
	}{
		{"unknown root", publisherRecords{foreign}, signed, ErrPublisherUnrecognized},
		{"no profile has complete evidence", publisherRecords{mixed, foreign}, signed, ErrPolicyRejected},
		{"missing log", publisherRecords{p}, edit(signed, missing), ErrMissingTransparency},
		{"invalid signature", publisherRecords{p}, edit(signed, badSig), ErrPolicyRejected},
		{"missing log and invalid signature", publisherRecords{p}, edit(signed, func(d map[string]any) { missing(d); badSig(d) }), ErrPolicyRejected},
		{"invalid log", publisherRecords{p}, edit(signed, func(d map[string]any) {
			entry := d["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)[0].(map[string]any)
			entry["inclusionPromise"].(map[string]any)["signedEntryTimestamp"] = "AAAA"
		}), ErrPolicyRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, e := verifyPublisher(t.Context(), tc.profiles, repo, digest, digest, tc.raw, nil)
			if m != nil || !errors.Is(e, tc.want) || (tc.want != ErrMissingTransparency && errors.Is(e, ErrMissingTransparency)) {
				t.Fatalf("match=%+v err=%v", m, e)
			}
		})
	}
}
