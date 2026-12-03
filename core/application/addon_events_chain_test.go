package application

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("an event from the chat of a trigger run", func() {
	// The tool calls of a chat turn carry no chain: the host finds it from
	// the run of the chat, for the triggers and for the subscribers.
	It("continues the chain of the run", func() {
		m, t := &fakeEventAddons{}, &fakeEventTriggers{chain: contract.EventChain{Trace: "ev-first", Hops: 4}}
		c := emitCall()
		c.ChatID = "chat1"
		Expect(emitHarness(m, t).Emit(context.Background(), c)).To(Succeed())
		Expect(t.chains).To(Equal([]contract.EventChain{t.chain}))
		Eventually(m.count).Should(Equal(1))
		Expect(m.delivered[0].Hops).To(Equal(4))
		Expect(m.delivered[0].Trace).To(Equal("ev-first"))
	})
})
