package studio

import (
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The grant of a turn is the intersection over the grants of the messages it
// carries, and a message with an unknown sender gives the empty grant.
var _ = Describe("the grant of a turn that carries several messages", func() {
	high := turnGrant{Binding: "b", Senders: []string{"U1"}, Caps: []string{"memory.write", "tools.write"}, Paired: true}
	low := turnGrant{Binding: "b", Senders: []string{"U2"}, Caps: []string{"memory.write"}}
	waiting := func(id, sender string) store.Pending {
		return store.Pending{ID: id, Sender: &session.Sender{ID: sender}}
	}

	It("holds what every sender holds", func() {
		var a accessState
		a.hold("c1", "p1", low)
		g, ok := a.carried("c1", true, &high, &session.Sender{ID: "U1"}, []store.Pending{waiting("p1", "U2")})
		Expect(ok).To(BeTrue())
		Expect(g.Caps).To(Equal([]string{"memory.write"}))
		Expect(g.Paired).To(BeFalse())
		Expect(g.Senders).To(ConsistOf("U1", "U2"))
	})

	It("gives the empty grant for a waiting message whose grant is not known", func() {
		var a accessState
		g, ok := a.carried("c1", true, &high, &session.Sender{ID: "U1"}, []store.Pending{waiting("gone", "U2")})
		Expect(ok).To(BeTrue(), "the turn carries a message of a connector")
		Expect(g.Caps).To(BeEmpty())
		Expect(g.Paired).To(BeFalse())
	})

	It("gives the empty grant for a message of an unknown sender", func() {
		var a accessState
		g, ok := a.carried("c1", true, nil, nil, []store.Pending{{ID: "p1"}})
		Expect(ok).To(BeFalse(), "no message comes from a connector, so the turn is not this function's to decide")
		Expect(g.Caps).To(BeEmpty())

		a.hold("c1", "p2", high)
		g, ok = a.carried("c1", true, nil, nil, []store.Pending{{ID: "p2", Sender: &session.Sender{ID: "U1"}}})
		Expect(ok).To(BeTrue())
		Expect(g.Caps).To(BeEmpty(), "the own message has neither a grant nor a sender")
	})

	It("does not share the grants of waiting messages between chats", func() {
		var a accessState
		a.hold("c1", "p1", high)
		g, ok := a.carried("c2", false, nil, nil, []store.Pending{waiting("p1", "U1")})
		Expect(ok).To(BeTrue())
		Expect(g.Caps).To(BeEmpty())
	})

	It("forgets the grant of a message that a turn took", func() {
		var a accessState
		a.hold("c1", "p1", high)
		a.drop("c1", []string{"p1"})
		g, _ := a.carried("c1", false, nil, nil, []store.Pending{waiting("p1", "U1")})
		Expect(g.Caps).To(BeEmpty())
	})
})

// A message can be taken by a turn between the moment the store has it and the
// moment its grant is stored under its ID.
var _ = Describe("the grant of a message that is being queued", func() {
	high := turnGrant{Binding: "b", Senders: []string{"U1"}, Caps: []string{"memory.write"}, Paired: true}

	It("is found by sender while the message is not stored yet, and not after", func() {
		var a accessState
		done := a.expect("c1", "U1", high)
		taken := []store.Pending{{ID: "p1", Sender: &session.Sender{ID: "U1"}}}
		g, ok := a.carried("c1", false, nil, nil, taken)
		Expect(ok).To(BeTrue())
		Expect(g.Caps).To(Equal([]string{"memory.write"}))
		Expect(g.Paired).To(BeTrue())

		other := []store.Pending{{ID: "p2", Sender: &session.Sender{ID: "U2"}}}
		g, _ = a.carried("c1", false, nil, nil, other)
		Expect(g.Caps).To(BeEmpty(), "the expectation of one sender is not another's")

		done()
		g, _ = a.carried("c1", false, nil, nil, taken)
		Expect(g.Caps).To(BeEmpty())
	})

	It("is forgotten with the chat", func() {
		var a accessState
		a.hold("c1", "p1", high)
		a.set("c1", high)
		a.forget("c1")
		_, held := a.get("c1")
		Expect(held).To(BeFalse())
		g, _ := a.carried("c1", false, nil, nil, []store.Pending{{ID: "p1", Sender: &session.Sender{ID: "U1"}}})
		Expect(g.Caps).To(BeEmpty())
	})
})
