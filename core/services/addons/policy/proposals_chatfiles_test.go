// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// chatFilesRuntime records, for each apply, the chat binding and whether the
// context marks the apply of a write tool that saves files into that chat
// (hostops.WithChatFiles). The runtime client copies both into the record of
// the live request, and only a marked apply may call workspace.import.
type chatFilesRuntime struct {
	*fixtureRuntime
	mu     sync.Mutex
	chats  []hostops.Binding
	marked []bool
}

func (r *chatFilesRuntime) Apply(ctx context.Context, e contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	b, _ := hostops.BindingOf(ctx)
	r.mu.Lock()
	r.chats, r.marked = append(r.chats, b), append(r.marked, hostops.ChatFilesOf(ctx))
	r.mu.Unlock()
	return r.fixtureRuntime.Apply(ctx, e, rev)
}

var _ = Describe("the apply of a write tool that saves files into its chat", Label("proposals", "binding", "chatfiles"), func() {
	ctx := context.Background()
	owner := named("owner")
	chatOf := hostops.Binding{Principal: "owner", ChatID: "chat-1"}

	open := func() (*brokerFixture, *chatFilesRuntime) {
		caps := contract.Capabilities{
			Tools: []string{"export", "held-export", "write"},
			ToolDefinitions: []contract.ToolDefinition{
				{Name: "export", Kind: contract.ToolKindWrite, ChatFiles: true},
				{Name: "held-export", Kind: contract.ToolKindWrite, ChatFiles: true, Approval: contract.ApprovalAlways},
				{Name: "write", Kind: contract.ToolKindWrite},
			},
		}
		rt := &chatFilesRuntime{fixtureRuntime: newFixtureRuntime()}
		f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt},
			&clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
				o.Tools = manifestTools{caps: caps}
				o.ConfirmPerson = func(a contract.Actor) bool { return strings.HasPrefix(a.CredentialID, "session:") }
			})
		DeferCleanup(func() { f.close() })
		return f, rt
	}

	It("marks the apply of a chatFiles tool that a chat proposed, for that chat", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", `{"tool":"export"}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = f.broker.ConfirmBound(hostops.WithBinding(ctx, chatOf), session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.marked).To(Equal([]bool{true}))
		Expect(rt.chats).To(Equal([]hostops.Binding{chatOf}))
	})

	It("does not mark a chatFiles tool that no chat proposed", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(ctx, owner, f.request(key, "op-1", "write", `{"tool":"export"}`))
		Expect(err).NotTo(HaveOccurred())
		// A chat that confirms does not lend its binding: the stored proposal
		// has no chat, so it saves no file anywhere.
		_, err = f.broker.ConfirmBound(hostops.WithBinding(ctx, chatOf), session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.marked).To(Equal([]bool{false}))
	})

	It("does not mark a write tool without chatFiles", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", `{"tool":"write"}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = f.broker.ConfirmBound(hostops.WithBinding(ctx, chatOf), session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.marked).To(Equal([]bool{false}))
		Expect(rt.chats).To(Equal([]hostops.Binding{chatOf}))
	})

	It("keeps the proposing chat when a person confirms a held call later, in another chat", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", `{"tool":"held-export"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(p.AwaitsPerson).To(BeTrue())
		other := hostops.Binding{Principal: "owner", ChatID: "chat-2"}
		_, err = f.broker.ConfirmBound(hostops.WithBinding(ctx, other), session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.marked).To(Equal([]bool{true}))
		Expect(rt.chats).To(Equal([]hostops.Binding{chatOf}), "the file goes to the chat that proposed the change")
	})

	It("keeps the mark of a stored proposal across a restart of the broker", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", `{"tool":"held-export"}`))
		Expect(err).NotTo(HaveOccurred())
		g := f.restart()
		_, err = g.broker.ConfirmBound(ctx, session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.marked).To(Equal([]bool{true}))
		Expect(rt.chats).To(Equal([]hostops.Binding{chatOf}))
	})
})
