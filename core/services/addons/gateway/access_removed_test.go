// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// revoker stands for the owner's revocation: it cancels the runs that a
// spec holds for a user and records what it was asked.
type revoker struct {
	mu    sync.Mutex
	asked []AccessRemovedCall
	runs  map[string]context.CancelFunc // by user
	fail  error
}

func (r *revoker) AccessRemoved(_ context.Context, userID string, addons []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, AccessRemovedCall{UserID: userID, Addons: addons})
	if r.fail != nil {
		return r.fail
	}
	if cancel := r.runs[userID]; cancel != nil {
		cancel()
	}
	return nil
}

var _ = Describe("AccessRemoved, the revocation forwarded to the owner", func() {
	ctx := context.Background()
	ok := func(context.Context, contract.Actor) error { return nil }
	admin := contract.Actor{UserID: "root", CredentialID: "session:s", Mode: "named-user"}
	bob := contract.Actor{UserID: "bob", CredentialID: "session:b", Mode: "named-user"}
	adminOnly := func(_ context.Context, a contract.Actor) error {
		if a.UserID != "root" {
			return ErrForbidden
		}
		return nil
	}
	var (
		rev   *revoker
		owner *Gateway
		front *Gateway
	)
	BeforeEach(func() {
		rev = &revoker{runs: map[string]context.CancelFunc{}}
		owner = &Gateway{Revalidate: ok, HostSettingsAdmin: adminOnly, AccessRevoker: rev}
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(owner)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front = &Gateway{Forward: cs["front-a"], Revalidate: ok}
	})

	It("cancels on the owner the work of the user when a frontend saves", func() {
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		rev.runs["bob"] = cancel
		Expect(front.AccessRemoved(ctx, admin, "bob", []string{"sample", "other"})).To(Succeed())
		Expect(run.Done()).To(BeClosed())
		Expect(rev.asked).To(Equal([]AccessRemovedCall{{UserID: "bob", Addons: []string{"sample", "other"}}}))
	})

	It("runs on the owner itself, with no forwarding", func() {
		Expect(owner.AccessRemoved(ctx, admin, "bob", []string{"sample"})).To(Succeed())
		Expect(rev.asked).To(HaveLen(1))
	})

	It("is for administrators only, checked on the owner", func() {
		for _, g := range []*Gateway{owner, front} {
			Expect(g.AccessRemoved(ctx, bob, "carol", []string{"sample"})).To(MatchError(ErrForbidden))
		}
		Expect(rev.asked).To(BeEmpty())
	})

	It("refuses a malformed call before anything is sent, and does nothing for no add-on", func() {
		for _, g := range []*Gateway{owner, front} {
			Expect(g.AccessRemoved(ctx, admin, "", []string{"sample"})).To(MatchError(ErrForbidden))
			Expect(g.AccessRemoved(ctx, admin, "bob", []string{"Not An ID"})).To(MatchError(ErrForbidden))
			Expect(g.AccessRemoved(ctx, admin, "bob", nil)).To(Succeed())
		}
		Expect(rev.asked).To(BeEmpty())
	})

	It("reports a revocation that failed on the owner, from either side", func() {
		rev.fail = errors.New("drain pending")
		for _, g := range []*Gateway{owner, front} {
			err := g.AccessRemoved(ctx, admin, "bob", []string{"sample"})
			Expect(err).To(HaveOccurred())
			Expect(err).NotTo(MatchError(ErrForbidden))
		}
	})

	It("is unavailable on an owner without the revocation", func() {
		owner.AccessRevoker = nil
		for _, g := range []*Gateway{owner, front} {
			Expect(g.AccessRemoved(ctx, admin, "bob", []string{"sample"})).To(MatchError(ErrUnavailable))
		}
	})
})
