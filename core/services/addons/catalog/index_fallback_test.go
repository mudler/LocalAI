// SPDX-License-Identifier: MIT
package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	cv "github.com/mudler/LocalAI/pkg/oci/cosignverify"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Exercise the real OCI fetch/cache and resolver publication, varying only
// what the two independent signature authorities answer about the pinned ref.
type indexDecision struct {
	err   error
	calls int
}

func (*indexDecision) PublisherRevision() (uint64, error) { return 1, nil }
func (d *indexDecision) AuditPublisherCheck(_ context.Context, _, digest string, _ cv.PublisherCheck) (*cv.PublisherMatch, error) {
	d.calls++
	if d.err != nil {
		return nil, d.err
	}
	return &cv.PublisherMatch{Revision: 1, Digest: digest}, nil
}

var _ = Describe("independent index verification paths", func() {
	outage := errors.New("upstream failure at a secret URL")
	DescribeTable("uses only an eligible public disk copy on outage", func(publicErr, privateErr error, seed string, want string) {
		srv, _ := ociLibraryRegistry()
		s := setup()
		url := pushLibrary(srv.URL, "libs/cache", LibraryArtifactType, libraryIndexBody())
		src := Source{ID: "library", Name: "Library", URL: url, Enabled: true, Policy: signedPolicy}
		Expect(s.Save(ctx, admin, src)).To(Succeed())
		decision := &indexDecision{}
		s.SetIndexPublishers(decision)
		var answer error
		stubLibraryVerifier(func(context.Context, VerificationPolicy, string) error { return answer })
		if seed != "" {
			if seed == "private" {
				answer = cv.ErrPolicyRejected
			}
			_, e := s.Refresh(ctx, src.ID)
			Expect(e).NotTo(HaveOccurred())
			if seed == "public" {
				expireLibraryCache(s, src)
			} else {
				_, e = os.Stat(s.libraryCacheDir(src))
				Expect(os.IsNotExist(e)).To(BeTrue())
			}
		}
		answer = publicErr
		decision.err = privateErr
		decision.calls = 0
		_, err := s.Refresh(ctx, src.ID)
		cache := s.cache[src.ID]
		if want == "private" {
			Expect(err).NotTo(HaveOccurred())
			Expect(cache.indexRevision).To(Equal(uint64(1)))
			Expect(cache.releases).To(HaveLen(1))
			_, e := os.Stat(s.libraryCacheDir(src))
			Expect(os.IsNotExist(e)).To(BeTrue())
			return
		}
		if want == "ok" {
			Expect(err).NotTo(HaveOccurred())
			Expect(cache.indexRevision).To(BeZero())
			Expect(cache.releases).To(HaveLen(1))
			return
		}
		Expect(err).To(MatchError(ErrRefresh))
		Expect(cache.releases).To(BeEmpty())
		if want == "credential" {
			Expect(err).To(MatchError(ErrCredential))
			Expect(decision.calls).To(BeZero())
			return
		}
		var refusal *IndexPublisherError
		Expect(errors.As(err, &refusal)).To(BeTrue())
		Expect(refusal.Code()).To(Equal(want))
		Expect(cache.err).To(ContainSubstring(want))
		Expect(cache.err).NotTo(ContainSubstring("secret"))
		Expect(errors.Is(err, cv.ErrPublisherUnavailable)).To(Equal(want == "publisher_unavailable"))
		Expect(errors.Is(err, cv.ErrPolicyRejected)).To(Equal(want != "publisher_unavailable"))
	},
		Entry("independent private verification succeeds during a public outage", outage, nil, "public", "private"),
		Entry("public outage, no applicable private trust", outage, cv.ErrPublisherUnrecognized, "public", "ok"),
		Entry("both unavailable, public cache", outage, cv.ErrPublisherUnavailable, "public", "ok"),
		Entry("public refused and policy unavailable", cv.ErrPolicyRejected, fmt.Errorf("secret: %w", cv.ErrPublisherUnavailable), "public", "publisher_unavailable"),
		Entry("public refused and signer unknown", cv.ErrPolicyRejected, cv.ErrPublisherUnrecognized, "public", "publisher_unrecognized"),
		Entry("applicable source pin refused", outage, cv.ErrPublisherSourcePin, "public", "publisher_source_pin"),
		Entry("invalid private evidence", outage, cv.ErrPolicyRejected, "public", "publisher_invalid_evidence"),
		Entry("private scope refused", cv.ErrPolicyRejected, cv.ErrRepositoryScope, "public", "publisher_repository_scope"),
		Entry("no reusable public bytes", outage, cv.ErrPublisherUnavailable, "", "publisher_unavailable"),
		Entry("private rows cannot cover an outage", outage, cv.ErrPublisherUnavailable, "private", "publisher_unavailable"),
		Entry("registry denies verifier access", &transport.Error{StatusCode: http.StatusForbidden}, outage, "public", "credential"),
	)
})
