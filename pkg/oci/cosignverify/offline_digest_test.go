// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"encoding/base64"
	"encoding/hex"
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

	It("checks the caller on disposable certificates of the same signer offline", func() {
		policy.Identity, policy.IdentityRegex, policy.SourceRepository = "", `^builder@example\.invalid$`, callerRepo
		for _, repo := range []string{callerRepo, otherCaller} {
			signed, err := authority.BundleFor(hexValue, identity, issuer, repo)
			Expect(err).NotTo(HaveOccurred())
			err = VerifyDigest(policy, authority, digest, signed)
			if repo == callerRepo {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ErrPolicyRejected))
			}
		}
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
			Expect(errors.Is(err, ErrUnknownAuthority)).To(BeFalse())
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

		It("distinguishes an intact unfamiliar file from invalid or conflicting evidence", func() {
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
			other, err := signing.New()
			Expect(err).NotTo(HaveOccurred())
			unfamiliar, err := NewVerifierWithTrustedMaterial(policy, nil, nil, other)
			Expect(err).NotTo(HaveOccurred())
			Expect(unfamiliar.VerifyManualFileDigest(digest, blob)).To(MatchError(ErrUnknownAuthority))
			hardRefusal(unfamiliar.VerifyDigest(digest, blob))
			hardRefusal(unfamiliar.VerifyManualFileDigest(digest, damaged))
			// Even a well-formed promise from a different log cannot explain a
			// bad signature under a log ID the host already knows.
			for id := range other.RekorLogs() {
				key, err := hex.DecodeString(id)
				Expect(err).NotTo(HaveOccurred())
				knownLog := edit(func(doc map[string]any) {
					entry := doc["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)[0].(map[string]any)
					entry["logId"] = map[string]any{"keyId": key}
				})
				hardRefusal(unfamiliar.VerifyManualFileDigest(digest, knownLog))
			}
			badBinding := edit(func(doc map[string]any) {
				entry := doc["verificationMaterial"].(map[string]any)["tlogEntries"].([]any)[0].(map[string]any)
				body, err := base64.StdEncoding.DecodeString(entry["canonicalizedBody"].(string))
				Expect(err).NotTo(HaveOccurred())
				altered := strings.Replace(string(body), digest.Hex, strings.Repeat("a", 64), 1)
				Expect(altered).NotTo(Equal(string(body)))
				entry["canonicalizedBody"] = []byte(altered)
			})
			hardRefusal(unfamiliar.VerifyManualFileDigest(digest, badBinding))
			hardRefusal(unfamiliar.VerifyManualFileDigest(mustHash("sha256:"+strings.Repeat("a", 64)), blob))
			for _, p := range []Policy{
				{Issuer: issuer, Identity: "another@example.invalid"},
				{Issuer: issuer, Identity: identity, SourceRepository: "https://example.invalid/other"},
				{Issuer: issuer, Identity: identity, NotBefore: time.Now().Add(time.Hour)},
			} {
				v, err := NewVerifierWithTrustedMaterial(p, nil, nil, other)
				Expect(err).NotTo(HaveOccurred())
				hardRefusal(v.VerifyManualFileDigest(digest, blob))
			}
			// A valid promise must not mask a bad proof, another entry or malformed timestamp.
			for _, mutate := range []func(map[string]any){
				func(m map[string]any) {
					m["tlogEntries"].([]any)[0].(map[string]any)["inclusionProof"] = map[string]any{"checkpoint": map[string]any{"envelope": "invalid"}, "treeSize": "1", "rootHash": "AAAA"}
				},
				func(m map[string]any) {
					entries := m["tlogEntries"].([]any)
					m["tlogEntries"] = append(entries, entries[0])
				},
				func(m map[string]any) {
					m["timestampVerificationData"] = map[string]any{"rfc3161Timestamps": []any{map[string]any{"signedTimestamp": "AAAA"}}}
				},
			} {
				mixed := edit(func(doc map[string]any) { mutate(doc["verificationMaterial"].(map[string]any)) })
				hardRefusal(unfamiliar.VerifyManualFileDigest(digest, mixed))
			}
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
			v, err := NewVerifierWithTrustedMaterial(policy, nil, inMemory(reg), authority)
			Expect(err).NotTo(HaveOccurred())
			exported, err := v.ExportBundle(context.Background(), ref)
			Expect(err).NotTo(HaveOccurred())
			Expect(VerifyDigest(policy, authority, mustHash(subject), exported)).To(Succeed())
		}
	})

	It("reports an unsigned image on export", func() {
		reg := &fakeRegistry{manifests: map[string]manifestEntry{}}
		v, err := NewVerifierWithTrustedMaterial(policy, nil, inMemory(reg), authority)
		Expect(err).NotTo(HaveOccurred())
		_, err = v.ExportBundle(context.Background(), "registry.invalid/image@sha256:"+hexValue)
		Expect(err).To(MatchError(ErrPolicyRejected))
	})
})
