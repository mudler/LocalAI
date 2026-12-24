package studio

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("who the owner of a connection is", func() {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	paired := func(id, chat string, me bool, at time.Time) connectors.PairedSender {
		return connectors.PairedSender{SenderID: id, Chat: chat, Me: me, At: at}
	}
	old := now.Add(-2 * connectors.PairedTTL)
	binding := func(p ...connectors.PairedSender) connectors.Binding {
		return connectors.Binding{NotifyChat: "D1", Paired: p}
	}
	answer := func(sender, chat string, direct bool) contract.ConnectorMessage {
		return contract.ConnectorMessage{SenderID: sender, Chat: chat, Direct: direct}
	}

	It("takes an account marked This is me, wherever it writes", func() {
		b := binding(paired("U1", "D9", true, now))
		Expect(answeredByOwner(b, answer("U1", "C1", false), "conv", true, now)).To(BeTrue())
	})

	DescribeTable("without a live mark on the sender",
		func(b connectors.Binding, m contract.ConnectorMessage, conversation string, place, want bool) {
			Expect(answeredByOwner(b, m, conversation, place, now)).To(Equal(want))
		},
		Entry("takes the private chat of the notices when nothing is marked", binding(), answer("U1", "D1", true), "", false, true),
		Entry("takes it for the paired account of that chat", binding(paired("U1", "D1", false, now)), answer("U1", "D1", true), "", false, true),
		Entry("refuses a message posted into a conversation", binding(), answer("U1", "D1", true), "conv", false, false),
		Entry("refuses a granted place", binding(), answer("U1", "D1", true), "", true, false),
		Entry("refuses another private chat", binding(), answer("U2", "D2", true), "", false, false),
		Entry("refuses a group, also the chat of the notices", binding(), answer("U1", "D1", false), "", false, false),
		Entry("refuses a binding with no chat of notices", connectors.Binding{}, answer("U1", "D1", true), "", false, false),
		Entry("refuses a chat that another paired account writes from", binding(paired("U2", "D1", false, now)), answer("U1", "D1", true), "", false, false),
		Entry("counts an expired mark as a mark", binding(paired("U9", "D9", true, old)), answer("U1", "D1", true), "", false, false),
		Entry("refuses the sender whose own mark expired", binding(paired("U1", "D1", true, old)), answer("U1", "D1", true), "", false, false),
		Entry("refuses when another account is marked", binding(paired("U9", "D9", true, now)), answer("U1", "D1", true), "", false, false),
	)
})
