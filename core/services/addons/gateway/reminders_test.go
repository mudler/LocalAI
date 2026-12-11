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

	It("is unavailable where no process can send", func() {
		owner.ReminderTester = nil
		for _, g := range []*Gateway{owner, front} {
			_, err := g.TestReminder(ctx, ann, "notes", "r1")
			Expect(err).To(MatchError(ErrUnavailable))
		}
	})
})
