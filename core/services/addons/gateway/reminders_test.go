// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"net/http"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type reminderTester struct{ asked []string }

func (t *reminderTester) TestReminder(_ context.Context, a contract.Actor, addonID, resource string) (ReminderTestResult, error) {
	t.asked = append(t.asked, a.UserID+" "+addonID+"/"+resource)
	return ReminderTestResult{Inbox: true, Connections: 2}, nil
}

var _ = Describe("the test reminder, forwarded to the owner", func() {
	ctx := context.Background()
	ok := func(context.Context, contract.Actor) error { return nil }
	ann := contract.Actor{UserID: "ann", CredentialID: "session:a", Mode: "named-user"}
	var (
		tester       *reminderTester
		owner, front *Gateway
	)
	BeforeEach(func() {
		tester = &reminderTester{}
		owner = &Gateway{Revalidate: ok, ReminderTester: tester}
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(owner)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front = &Gateway{Forward: cs["front-a"], Revalidate: ok}
	})

	It("runs on the owner for the caller, from either side", func() {
		for _, g := range []*Gateway{owner, front} {
			out, err := g.TestReminder(ctx, ann, "notes", "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(Equal(ReminderTestResult{Inbox: true, Connections: 2}))
		}
		Expect(tester.asked).To(Equal([]string{"ann notes/r1", "ann notes/r1"}))
	})

	It("keeps the add-on check of the owner", func() {
		owner.Access = func(context.Context, contract.Actor, string) error { return ErrForbidden }
		for _, g := range []*Gateway{owner, front} {
			_, err := g.TestReminder(ctx, ann, "notes", "r1")
			Expect(err).To(HaveOccurred())
		}
		Expect(tester.asked).To(BeEmpty())
	})

	It("takes the named person on a host with one local owner, for this call only", func() {
		local := contract.Actor{UserID: "local-owner", CredentialID: "local-owner", Mode: "local-owner"}
		onlyLocal := func(_ context.Context, a contract.Actor) error {
			if a != local {
				return ErrForbidden
			}
			return nil
		}
		person := func(_ context.Context, a contract.Actor) error {
			if a != ann {
				return ErrForbidden
			}
			return nil
		}
		owner.Revalidate, owner.Access, owner.ReminderPerson = onlyLocal, func(_ context.Context, a contract.Actor, _ string) error {
			return onlyLocal(ctx, a)
		}, person
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(owner)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front = &Gateway{Forward: cs["front-a"], Revalidate: onlyLocal, ReminderPerson: person}
		for _, g := range []*Gateway{owner, front} {
			_, err := g.TestReminder(ctx, ann, "notes", "r1")
			Expect(err).NotTo(HaveOccurred())
			// A name that the account check does not know is refused.
			mallory := ann
			mallory.UserID = "mallory"
			_, err = g.TestReminder(ctx, mallory, "notes", "r1")
			Expect(err).To(HaveOccurred())
			_, err = g.Apps(ctx, ann)
			Expect(err).To(HaveOccurred())
		}
		Expect(tester.asked).To(Equal([]string{"ann notes/r1", "ann notes/r1"}))
		// A frontend that skips its own check is still checked by the owner.
		front.ReminderPerson = func(context.Context, contract.Actor) error { return nil }
		_, err := front.TestReminder(ctx, contract.Actor{UserID: "mallory", CredentialID: "session:a", Mode: "named-user"}, "notes", "r1")
		Expect(err).To(HaveOccurred())
		Expect(tester.asked).To(HaveLen(2))
	})

	It("is unavailable where no process can send", func() {
		owner.ReminderTester = nil
		for _, g := range []*Gateway{owner, front} {
			_, err := g.TestReminder(ctx, ann, "notes", "r1")
			Expect(err).To(MatchError(ErrUnavailable))
		}
	})
})
