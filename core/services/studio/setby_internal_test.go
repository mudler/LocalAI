package studio

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("who a turn of a connector chat was asked by", func() {
	ada := session.SetBySender{ID: "U1", Username: "ada", Chat: "G1", Thread: "7", Direct: true, Roles: []string{"r1"}}
	bob := session.SetBySender{ID: "U2", Chat: "G1"}

	It("goes to a chat worker with the grant", func() {
		g := turnGrant{Binding: "b1", Senders: []string{"U1"}, Who: []session.SetBySender{ada}}
		Expect(grantOf(g.wire()).Who).To(Equal(g.Who))
	})

	It("holds every sender of a turn", func() {
		a := turnGrant{Binding: "b1", Senders: []string{"U1"}, Who: []session.SetBySender{ada}}
		b := turnGrant{Binding: "b1", Senders: []string{"U2"}, Who: []session.SetBySender{bob}}
		Expect(a.merge(b).Who).To(Equal([]session.SetBySender{ada, bob}))
		Expect(a.merge(a).Who).To(Equal([]session.SetBySender{ada}))
	})

	DescribeTable("the record of work that two had a hand in",
		func(a, b, want *session.SetBy) {
			Expect(session.WeakestSetBy(a, b)).To(Equal(want))
		},
		Entry("one gave nothing", &session.SetBy{Binding: "b1", Senders: []session.SetBySender{ada}}, nil, nil),
		Entry("the other gave nothing", nil, &session.SetBy{Typed: true}, nil),
		Entry("typed words and a sender", &session.SetBy{Typed: true}, &session.SetBy{Binding: "b1", Senders: []session.SetBySender{ada}}, nil),
		Entry("typed words twice", &session.SetBy{Typed: true}, &session.SetBy{Typed: true}, &session.SetBy{Typed: true}),
		Entry("two connections", &session.SetBy{Binding: "b1", Senders: []session.SetBySender{ada}}, &session.SetBy{Binding: "b2", Senders: []session.SetBySender{ada}}, nil),
		Entry("two senders", &session.SetBy{Binding: "b1", Senders: []session.SetBySender{ada}}, &session.SetBy{Binding: "b1", Senders: []session.SetBySender{bob, ada}},
			&session.SetBy{Binding: "b1", Senders: []session.SetBySender{ada, bob}}),
	)
})
