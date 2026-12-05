// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// noRekorKey keeps Fulcio and CT trust intact; only the key needed to
// authenticate the existing log entry is absent from host trust.
type noRekorKey struct{ root.TrustedMaterial }

func (noRekorKey) RekorLogs() map[string]*root.TransparencyLog { return nil }

// inMemory serves reg without a socket, so the registry is reachable only
// through the transport it is given to.
func inMemory(reg http.Handler) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		reg.ServeHTTP(rec, r)
		res := rec.Result()
		res.Request = r
		return res, nil
	})
}

var _ = Describe("verification of an exported bundle", func() {
	const (
		identity = "builder@example.invalid"
		issuer   = "https://issuer.invalid"
		hexValue = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	var (
		authority *signing.Authority
		digest    v1.Hash
		blob      []byte
		policy    Policy
	)

	BeforeEach(func() {
		previous := http.DefaultTransport
		http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			defer GinkgoRecover()
			Fail("unexpected network request to " + r.URL.String())
			return nil, errors.New("no network")
		})
		DeferCleanup(func() { http.DefaultTransport = previous })

		var err error
		authority, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		digest = mustHash("sha256:" + hexValue)
		blob, err = authority.Bundle(hexValue, identity, issuer)
		Expect(err).NotTo(HaveOccurred())
		policy = Policy{Issuer: issuer, Identity: identity}
	})

	edit := func(change func(doc map[string]any)) []byte {
		var doc map[string]any
		Expect(json.Unmarshal(blob, &doc)).To(Succeed())
		change(doc)
		out, err := json.Marshal(doc)
		Expect(err).NotTo(HaveOccurred())
		return out
	}

	It("accepts a valid signature", func() {
		Expect(VerifyDigest(policy, authority, digest, blob)).To(Succeed())
	})

	It("rejects another identity", func() {
		policy.Identity = "attacker@example.invalid"
		Expect(VerifyDigest(policy, authority, digest, blob)).To(MatchError(ErrPolicyRejected))
	})

	It("rejects another digest", func() {
		other := mustHash("sha256:" + strings.Repeat("a", 64))
		Expect(VerifyDigest(policy, authority, other, blob)).To(MatchError(ErrPolicyRejected))
	})

	It("rejects another authority", func() {
		other, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		Expect(VerifyDigest(policy, other, digest, blob)).To(MatchError(ErrPolicyRejected))
	})

	It("rejects an altered signature", func() {
		altered := edit(func(doc map[string]any) {
			doc["messageSignature"].(map[string]any)["signature"] = "AAAA"
		})
		Expect(VerifyDigest(policy, authority, digest, altered)).To(MatchError(ErrPolicyRejected))
	})

	It("rejects a removed transparency log entry", func() {
		altered := edit(func(doc map[string]any) {
			doc["verificationMaterial"].(map[string]any)["tlogEntries"] = []any{}
		})
		Expect(VerifyDigest(policy, authority, digest, altered)).To(MatchError(ErrPolicyRejected))
	})

	Describe("manual file diagnosis", func() {
		var missing []byte
		var verifier *Verifier
		removeLog := func(doc map[string]any) { delete(doc["verificationMaterial"].(map[string]any), "tlogEntries") }
		BeforeEach(func() {
			missing = edit(removeLog)
			var err error
			verifier, err = NewVerifierWithTrustedMaterial(policy, nil, nil, authority)
			Expect(err).NotTo(HaveOccurred())
		})
		hardRefusal := func(err error) {
			Expect(err).To(MatchError(ErrPolicyRejected))
			Expect(errors.Is(err, ErrMissingTransparency)).To(BeFalse())
		}

		It("classifies absent log evidence as a refusal only on the manual path", func() {
			Expect(verifier.VerifyManualFileDigest(digest, blob)).To(Succeed())
			err := verifier.VerifyManualFileDigest(digest, missing)
			Expect(err).To(MatchError(ErrMissingTransparency))
			Expect(err).To(MatchError(ErrPolicyRejected))
			hardRefusal(verifier.VerifyDigest(digest, missing))
		})

		It("rejects a mixed signature, digest or parsing failure", func() {
			hardRefusal(verifier.VerifyManualFileDigest(mustHash("sha256:"+strings.Repeat("a", 64)), missing))
			hardRefusal(verifier.VerifyManualFileDigest(digest, []byte("not a bundle")))
			hardRefusal(verifier.VerifyManualFileDigest(digest, edit(func(doc map[string]any) {
				removeLog(doc)
				doc["messageSignature"].(map[string]any)["signature"] = "AAAA"
			})))
			hardRefusal(verifier.VerifyManualFileDigest(digest, edit(func(doc map[string]any) {
				removeLog(doc)
				doc["messageSignature"].(map[string]any)["messageDigest"].(map[string]any)["algorithm"] = "SHA2_512"
			})))
		})

		It("cannot classify a present entry from an unknown log, even for an otherwise valid signature", func() {
			withoutLogKey, err := NewVerifierWithTrustedMaterial(policy, nil, nil, noRekorKey{authority})
			Expect(err).NotTo(HaveOccurred())
			// With the log key the original is valid and the damaged promise is not.
			// Without it the host has no cryptographic basis for that distinction.
			damaged := edit(func(doc map[string]any) {
				entries := doc["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)
				Expect(entries).To(HaveLen(1))
				entries[0].(map[string]any)["inclusionPromise"].(map[string]any)["signedEntryTimestamp"] = "AAAA"
			})
			Expect(verifier.VerifyManualFileDigest(digest, blob)).To(Succeed())
			hardRefusal(verifier.VerifyManualFileDigest(digest, damaged))
			hardRefusal(withoutLogKey.VerifyManualFileDigest(digest, blob))
			hardRefusal(withoutLogKey.VerifyManualFileDigest(digest, damaged))
		})

		It("never discards present but invalid log or timestamp evidence", func() {
			hardRefusal(verifier.VerifyManualFileDigest(digest, edit(func(doc map[string]any) {
				entry := doc["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)[0].(map[string]any)
				entry["inclusionPromise"].(map[string]any)["signedEntryTimestamp"] = "AAAA"
			})))
			hardRefusal(verifier.VerifyManualFileDigest(digest, edit(func(doc map[string]any) {
				removeLog(doc)
				doc["verificationMaterial"].(map[string]any)["timestampVerificationData"] = map[string]any{
					"rfc3161Timestamps": []any{map[string]any{"signedTimestamp": "AAAA"}},
				}
			})))
		})

		It("cannot relax signer, source repository, root or signing-time constraints", func() {
			other, err := signing.New()
			Expect(err).NotTo(HaveOccurred())
			for _, tc := range []struct {
				p     Policy
				trust *signing.Authority
			}{
				{Policy{Issuer: issuer, Identity: "other@example.invalid"}, authority},
				{Policy{Issuer: issuer, Identity: identity, SourceRepository: "https://example.invalid/repo"}, authority},
				{Policy{Issuer: issuer, Identity: identity, NotBefore: time.Now().Add(-time.Hour)}, authority},
				{policy, other},
			} {
				v, err := NewVerifierWithTrustedMaterial(tc.p, nil, nil, tc.trust)
				Expect(err).NotTo(HaveOccurred())
				hardRefusal(v.VerifyManualFileDigest(digest, missing))
			}
		})
	})

	It("rejects bytes that are not a bundle", func() {
		Expect(VerifyDigest(policy, authority, digest, []byte(`{"not":"a bundle"}`))).To(MatchError(ErrPolicyRejected))
	})

	It("rejects missing trust and an unusable policy", func() {
		Expect(VerifyDigest(policy, nil, digest, blob)).To(MatchError(ErrPolicyRejected))
		Expect(VerifyDigest(Policy{}, authority, digest, blob)).To(MatchError(ErrPolicyRejected))
	})

	It("rejects a signature older than NotBefore", func() {
		policy.NotBefore = time.Now().Add(time.Hour)
		Expect(VerifyDigest(policy, authority, digest, blob)).To(MatchError(ErrPolicyRejected))
	})

	It("verifies what ExportBundle read from a registry", func() {
		_, subject := signedByCosignWithoutReferrersAPI(nil)
		signed, err := authority.Bundle(strings.TrimPrefix(subject, "sha256:"), identity, issuer)
		Expect(err).NotTo(HaveOccurred())
		reg, _ := signedByCosignWithoutReferrersAPI(signed)
		for _, ref := range []string{"registry.invalid/image@" + subject, "registry.invalid/image:v1"} {
			reg.manifests["v1"] = reg.manifests[subject]
			exported, err := ExportBundle(context.Background(), ref, inMemory(reg))
			Expect(err).NotTo(HaveOccurred())
			Expect(VerifyDigest(policy, authority, mustHash(subject), exported)).To(Succeed())
		}
	})

	It("reports an unsigned image on export", func() {
		reg := &fakeRegistry{manifests: map[string]manifestEntry{}}
		_, err := ExportBundle(context.Background(), "registry.invalid/image@sha256:"+hexValue, inMemory(reg))
		Expect(err).To(MatchError(ErrPolicyRejected))
	})
})
