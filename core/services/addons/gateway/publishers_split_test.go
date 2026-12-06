// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"net/http"
	"os"
)

var _ = Describe("publisher policy on the designated owner", func() {
	It("checks the signed named actor at the owner and commits only reviewed scope", func() {
		s, e := publishers.Open(GinkgoT().TempDir())
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(s.Close)
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			g := &Gateway{PublisherStore: s, Revalidate: func(context.Context, contract.Actor) error { return ErrForbidden }, PublisherAdmin: func(_ context.Context, a contract.Actor) error {
				if a.UserID != "admin" {
					return ErrForbidden
				}
				return nil
			}}
			h, e := c.OwnerHandler(g)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front := &Gateway{Forward: cs["front-a"], PublisherAdmin: func(context.Context, contract.Actor) error { return nil }}
		a := contract.Actor{Mode: "named-user", UserID: "admin", CredentialID: "session:1"}
		root, e := os.ReadFile("../publishers/testdata/root.json")
		Expect(e).NotTo(HaveOccurred())
		d := publishers.Draft{Label: "Example", TrustedRoot: root, Issuer: "https://issuer.example", Identity: "user@example.org", Repositories: []string{"r.example/t/a"}}
		body, e := json.Marshal(d)
		Expect(e).NotTo(HaveOccurred())
		preview := PublisherCall{Op: "preview", Body: body}
		plain := a
		plain.UserID = "user"
		for _, call := range []PublisherCall{{Op: "list"}, preview, {Op: "save", Body: body}, {Op: "remove", ID: "0123456789abcdef0123456789abcdef"}} {
			_, e = front.Publishers(human, plain, call)
			Expect(e).To(HaveOccurred())
		}
		synthetic := contract.Actor{Mode: "local-owner", UserID: "local-owner", CredentialID: "local-owner"}
		_, e = front.Publishers(human, synthetic, PublisherCall{Op: "list"})
		Expect(e).To(MatchError(ErrForbidden))
		_, e = front.Publishers(context.Background(), a, preview)
		Expect(e).To(MatchError(ErrForbidden))
		key := a
		key.CredentialID = "key:x"
		_, e = front.Publishers(human, key, preview)
		Expect(e).To(MatchError(ErrForbidden))
		r := data[struct {
			Fingerprint string
			ReviewToken string
		}](front.Publishers(human, a, preview))
		Expect(r.Fingerprint).NotTo(BeEmpty())
		in := publishers.Enrollment{Draft: d, ExpectedFingerprint: r.Fingerprint, ReviewToken: r.ReviewToken}
		body, e = json.Marshal(in)
		Expect(e).NotTo(HaveOccurred())
		saved := data[publishers.Review](front.Publishers(human, a, PublisherCall{Op: "save", Body: body}))
		Expect(saved.Revision).To(Equal(uint64(2)))
		raw, e := front.Publishers(context.Background(), key, PublisherCall{Op: "list"})
		Expect(e).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("trustedRoot"))
		Expect(string(raw)).To(ContainSubstring(saved.Publisher.ID))
		rm := PublisherCall{Op: "remove", ID: saved.Publisher.ID, Body: json.RawMessage(`{"revision":1}`)}
		_, e = front.Publishers(human, a, rm)
		Expect(typeOf(e)).To(Equal("policy_changed"))
		rm.Body = json.RawMessage(`{"revision":2}`)
		_, e = front.Publishers(human, a, rm)
		Expect(e).NotTo(HaveOccurred())
		snap, e := s.Snapshot()
		Expect(e).NotTo(HaveOccurred())
		Expect(snap.Revision).To(Equal(uint64(3)))
		Expect(snap.Profiles).To(BeEmpty())
	})
})
