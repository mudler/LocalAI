// SPDX-License-Identifier: MIT
package hostops

import (
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("EndActor, the end of a user's leases of an add-on", func() {
	as := func(addon, op, user string) contract.Envelope {
		e := env(addon, op, "act", time.Now().Add(time.Minute))
		e.Request.Action = "act"
		e.Authority.Actor.UserID = user
		return e
	}
	leased := func(in *InFlight, addon, op, user string) {
		end := in.BeginRuntime(as(addon, op, user), Binding{Principal: user, ChatID: "c1"}, true, "inc1")
		Expect(in.Lease(addon, op, "inc1", "job-"+op, time.Now().Add(time.Hour))).To(Succeed())
		end()
	}
	live := func(in *InFlight, addon, op string) bool {
		_, _, _, ok := in.LookupLive(addon, op)
		return ok
	}

	It("ends the leases of the user for the add-on and leaves the others", func() {
		in := NewInFlight()
		leased(in, "sandbox", "op1", "u1")
		leased(in, "sandbox", "op2", "u2")
		leased(in, "other", "op3", "u1")
		in.EndActor("sandbox", "u1")
		Expect(live(in, "sandbox", "op1")).To(BeFalse())
		Expect(live(in, "sandbox", "op2")).To(BeTrue())
		Expect(live(in, "other", "op3")).To(BeTrue())
		Expect(in.Leases("sandbox")).To(Equal(1))
	})

	It("takes the authority of the user's running request away, and its lease too", func() {
		in := NewInFlight()
		end := in.BeginRuntime(as("sandbox", "op1", "u1"), Binding{}, false, "inc1")
		defer end()
		in.EndActor("sandbox", "u1")
		Expect(live(in, "sandbox", "op1")).To(BeFalse())
		Expect(in.Lease("sandbox", "op1", "inc1", "job-x", time.Now().Add(time.Hour))).NotTo(Succeed())
		end()
		Expect(live(in, "sandbox", "op1")).To(BeFalse())
	})

	It("does nothing for an empty user or add-on", func() {
		in := NewInFlight()
		leased(in, "sandbox", "op1", "u1")
		in.EndActor("", "u1")
		in.EndActor("sandbox", "")
		Expect(live(in, "sandbox", "op1")).To(BeTrue())
	})
})
