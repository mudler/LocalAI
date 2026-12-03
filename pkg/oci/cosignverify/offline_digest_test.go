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
)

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
