package studio

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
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

var _ = Describe("who the run of a trigger works for", func() {
	ctx := context.Background()
	var s *Service
	BeforeEach(func() {
		st, err := triggers.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		for _, t := range []triggers.Trigger{
			{ID: "mine", Owner: "o", Kind: triggers.KindSchedule},
			{ID: "cys", Owner: "o", Kind: triggers.KindSchedule, ByOther: true, ByName: "Cy"},
			{ID: "watch", Owner: "o", Kind: triggers.KindEvent, ByOther: true, ByName: "Cy"},
			{ID: "rem", Owner: "o", Kind: triggers.KindReminder, Reminder: &triggers.Reminder{ParentID: "watch", Key: "k"}},
		} {
			Expect(st.PutTrigger(ctx, t)).To(Succeed())
		}
		s = &Service{}
		s.triggers = &Triggers{o: TriggerOptions{Store: st}}
	})
	run := func(trigger string) (contract.Requester, bool) {
		return s.requesterOf(ctx, session.ChatRecord{ID: "run-" + trigger, Principal: "o", Origin: session.OriginTrigger, OriginID: trigger})
	}

	It("is the person who set the trigger up", func() {
		r, ok := run("cys")
		Expect(ok).To(BeTrue())
		Expect(r).To(Equal(contract.Requester{Name: "Cy"}))
		r, _ = run("rem")
		Expect(r).To(Equal(contract.Requester{Name: "Cy"}), "a reminder is for who set up its watch")
	})

	It("is the owner for a trigger of their own", func() {
		r, ok := run("mine")
		Expect(ok && !r.Owner).To(BeFalse())
	})

	It("is not taken to be the owner when the trigger cannot be read", func() {
		r, ok := run("gone")
		Expect(ok).To(BeTrue())
		Expect(r.Owner).To(BeFalse())
	})
})

var _ = Describe("a report that joins a turn the owner typed", func() {
	ctx := context.Background()
	mine := store.Pending{SetBy: &session.SetBy{Typed: true}}

	It("leaves the turn the owner's, without the rights of typed words", func() {
		s := &Service{}
		s.access.set("c", turnGrant{Typed: true})
		s.access.narrow("c", turnGrant{ByOwner: ownersWork([]store.Pending{mine})})
		g, held := s.access.get("c")
		Expect(held).To(BeTrue())
		Expect(g.Typed).To(BeFalse())
		r, ok := s.requesterOf(ctx, session.ChatRecord{ID: "c", Origin: session.OriginConnector})
		Expect(ok).To(BeTrue())
		Expect(r).To(Equal(contract.Requester{Owner: true}))
	})

	It("does not for the report of work of somebody else, or of nobody", func() {
		for _, p := range []store.Pending{
			{SetBy: &session.SetBy{Senders: []session.SetBySender{{}}}},
			{},
		} {
			Expect(ownersWork([]store.Pending{mine, p})).To(BeFalse())
		}
	})
})
