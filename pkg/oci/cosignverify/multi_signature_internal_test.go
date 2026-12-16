// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// An image can carry several signatures, for example one made before the
// signing repository was renamed and one made after. One of them must satisfy
// the whole policy by itself.
var _ = Describe("an image with several signatures", func() {
	const (
		issuer  = "https://issuer.invalid"
		oldID   = "old@example.invalid"
		newID   = "new@example.invalid"
		oldRepo = "https://github.com/example-org/old"
		newRepo = "https://github.com/example-org/new"
	)
	var (
		authority *signing.Authority
		hex       string
		subject   string
	)
	BeforeEach(func() {
		var err error
		authority, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		_, subject = registryWithReferrers()
		hex = strings.TrimPrefix(subject, "sha256:")
	})

	signed := func(identity, repository string) referrer {
		GinkgoHelper()
		b, err := authority.BundleFor(hex, identity, issuer, repository)
		Expect(err).NotTo(HaveOccurred())
		return referrer{advertised: true, bundle: b}
	}
	junk := func(i int) referrer {
		return referrer{advertised: true, bundle: fmt.Appendf(nil, `{"junk":%d}`, i)}
	}
	serve := func(h http.Handler) string {
		srv := httptest.NewServer(h)
		DeferCleanup(srv.Close)
		return srv.Listener.Addr().String() + "/image@" + subject
	}
	policy := Policy{Issuer: issuer, Identity: newID, SourceRepository: newRepo}
	verifyRefs := func(refs ...referrer) error {
		GinkgoHelper()
		reg, _ := registryWithReferrers(refs...)
		v, err := NewVerifierWithTrustedMaterial(policy, nil, nil, authority)
		Expect(err).NotTo(HaveOccurred())
		return v.VerifyImage(context.Background(), serve(reg))
	}

	It("passes when the second signature satisfies the policy", func() {
		Expect(verifyRefs(signed(oldID, oldRepo), signed(newID, newRepo))).To(Succeed())
	})

	It("passes when the matching signature is not advertised as a bundle", func() {
		second := signed(newID, newRepo)
		second.advertised = false
		Expect(verifyRefs(signed(oldID, oldRepo), second)).To(Succeed())
	})

	It("refuses when no signature matches", func() {
		err := verifyRefs(signed(oldID, oldRepo), signed(oldID, newRepo), junk(1))
		Expect(errors.Is(err, ErrPolicyRejected)).To(BeTrue(), "got %v", err)
	})

	It("never combines the properties of two signatures", func() {
		err := verifyRefs(signed(newID, oldRepo), signed(oldID, newRepo))
		Expect(errors.Is(err, ErrPolicyRejected)).To(BeTrue(), "got %v", err)
	})

	It("passes when a signature matches and another referrer cannot be read", func() {
		down := signed(oldID, oldRepo)
		down.unavailable = true
		Expect(verifyRefs(down, signed(newID, newRepo))).To(Succeed())
	})

	It("reports the outage when the readable signatures are all rejected", func() {
		down := signed(newID, newRepo)
		down.unavailable = true
		err := verifyRefs(signed(oldID, oldRepo), down, junk(1))
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(err, ErrPolicyRejected)).To(BeFalse(), "got %v", err)
	})

	It("finds the signature that is the last one inside the bound", func() {
		refs := []referrer{}
		for i := range maxReferrersInspected - 1 {
			refs = append(refs, junk(i))
		}
		Expect(verifyRefs(append(refs, signed(newID, newRepo))...)).To(Succeed())
	})

	DescribeTable("fetches no more referrers than the bound",
		func(advertised bool) {
			refs := []referrer{}
			for i := range maxReferrersInspected + 5 {
				r := junk(i)
				r.advertised = advertised
				refs = append(refs, r)
			}
			last := signed(newID, newRepo)
			last.advertised = advertised
			reg, _ := registryWithReferrers(append(refs, last)...)
			var manifests atomic.Int32
			ref := serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/manifests/sha256:") && r.Method == http.MethodGet {
					manifests.Add(1)
				}
				reg.ServeHTTP(w, r)
			}))
			v, err := NewVerifierWithTrustedMaterial(policy, nil, nil, authority)
			Expect(err).NotTo(HaveOccurred())
			err = v.VerifyImage(context.Background(), ref)
			Expect(errors.Is(err, ErrPolicyRejected)).To(BeTrue(), "got %v", err)
			Expect(manifests.Load()).To(BeNumerically("==", maxReferrersInspected))
		},
		Entry("advertised bundles", true),
		Entry("unadvertised referrers", false),
	)

	Context("checked against reviewed publishers", func() {
		var lookups int
		publish := func(identity string, pin Policy, refs ...referrer) (*PublisherMatch, error) {
			GinkgoHelper()
			rootJSON, err := authority.TrustedRootJSON()
			Expect(err).NotTo(HaveOccurred())
			reg, _ := registryWithReferrers(refs...)
			pinned := serve(reg)
			repo, _, _ := strings.Cut(pinned, "@")
			lookups = 0
			v, err := NewVerifier(pin, nil, nil)
			Expect(err).NotTo(HaveOccurred())
			return v.VerifyPublisherImage(context.Background(), lookupFunc(func() []PublisherProfile {
				lookups++
				return []PublisherProfile{{ID: "p", Revision: 1, Issuer: issuer, Identity: identity, Repositories: []string{repo}, TrustedRootJSON: rootJSON}}
			}), pinned)
		}

		It("returns the signer and evidence of the signature that passed", func() {
			passing := signed(newID, newRepo)
			match, err := publish(newID, policy, signed(oldID, oldRepo), passing)
			Expect(err).NotTo(HaveOccurred())
			Expect(match.Identity).To(Equal(newID))
			// The evidence digest is over the bundle as sigstore re-encodes it,
			// so compare with a lookup that has only the passing signature.
			alone, err := publish(newID, policy, passing)
			Expect(err).NotTo(HaveOccurred())
			Expect(match.EvidenceDigest).To(Equal(alone.EvidenceDigest))
		})

		It("reads the publisher records once", func() {
			_, err := publish(newID, policy, signed(oldID, oldRepo), signed(newID, newRepo))
			Expect(err).NotTo(HaveOccurred())
			Expect(lookups).To(Equal(1))
		})

		It("does not combine the profile of one signature with the source pin of another", func() {
			_, err := publish(newID, policy, signed(newID, oldRepo), signed(oldID, newRepo))
			Expect(errors.Is(err, ErrPolicyRejected)).To(BeTrue(), "got %v", err)
			code, _ := PublisherReason(err)
			Expect(code).To(Equal("publisher_source_pin"))
		})
	})

	Context("exported for an offline host", func() {
		export := func(refs ...referrer) []byte {
			GinkgoHelper()
			reg, _ := registryWithReferrers(refs...)
			v, err := NewVerifierWithTrustedMaterial(policy, nil, nil, authority)
			Expect(err).NotTo(HaveOccurred())
			out, err := v.ExportBundle(context.Background(), serve(reg))
			Expect(err).NotTo(HaveOccurred())
			return out
		}

		It("takes the signature that satisfies the policy", func() {
			out := export(signed(oldID, oldRepo), signed(newID, newRepo))
			Expect(VerifyDigest(policy, authority, mustHash(subject), out)).To(Succeed())
		})

		It("still exports a signature when none satisfies the policy", func() {
			out := export(signed(oldID, oldRepo), signed(oldID, newRepo))
			Expect(VerifyDigest(Policy{Issuer: issuer, Identity: oldID, SourceRepository: oldRepo}, authority, mustHash(subject), out)).To(Succeed())
		})
	})
})

type lookupFunc func() []PublisherProfile

func (f lookupFunc) LookupPublishers(context.Context, string) ([]PublisherProfile, error) {
	return f(), nil
}
