package studio

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

var _ = Describe("who asked in a turn", func() {
	It("keeps the turn not the owner's once one sender is not, also over the wire to a worker", func() {
		mine := turnGrant{Senders: []string{"U1"}}
		theirs := turnGrant{Senders: []string{"U2"}, Others: true, Other: "Bea"}
		for _, g := range []turnGrant{mine.merge(theirs), theirs.merge(mine), turnGrant{Typed: true}.merge(theirs)} {
			Expect(g.Others).To(BeTrue())
			Expect(g.Other).To(Equal("Bea"))
		}
		Expect(mine.merge(mine).Others).To(BeFalse())
		back := grantOf(theirs.wire())
		Expect(back.Others).To(BeTrue())
		Expect(back.Other).To(Equal("Bea"))
		Expect(grantOf(mine.wire()).Others).To(BeFalse())
		old := mine.wire()
		old.Owner = false
		Expect(grantOf(old).Others).To(BeTrue(), "a frontend that does not say reads as somebody else")
	})

	It("does not take a turn with a message of unknown origin for the owner's", func() {
		var a accessState
		g, carried := a.carried("c1", true, &turnGrant{Senders: []string{"U1"}}, nil, nil)
		Expect(carried).To(BeTrue())
		Expect(g.Others).To(BeFalse())
		g, carried = a.carried("c1", true, &turnGrant{Senders: []string{"U1"}}, nil, []store.Pending{{ID: "lost", Sender: &session.Sender{ID: "U2"}}})
		Expect(carried).To(BeTrue())
		Expect(g.Others).To(BeTrue())
	})
})
