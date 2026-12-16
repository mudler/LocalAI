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

// bindingRuntime records the chat binding that the context of each apply
// carries. The runtime client copies that binding into the record of the live
// request, and the workspace host operations of the add-on act with the access
// of that chat. Without it they act with the whole home of the user.
type bindingRuntime struct {
	*fixtureRuntime
	mu    sync.Mutex
	seen  []hostops.Binding
	bound []bool
}

func (r *bindingRuntime) Apply(ctx context.Context, e contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	b, ok := hostops.BindingOf(ctx)
	r.mu.Lock()
	r.seen, r.bound = append(r.seen, b), append(r.bound, ok)
	r.mu.Unlock()
	return r.fixtureRuntime.Apply(ctx, e, rev)
}

var _ = Describe("a held write that a person confirms later", Label("proposals", "approval", "binding"), func() {
	ctx := context.Background()
	owner := named("owner")
	const args = `{"tool":"attach","path":"/report.pdf"}`
	chatOf := hostops.Binding{Principal: "owner", ChatID: "fenced-chat"}

	open := func() (*brokerFixture, *bindingRuntime) {
		caps := contract.Capabilities{
			Tools: []string{"attach"},
			ToolDefinitions: []contract.ToolDefinition{
				{Name: "attach", Kind: contract.ToolKindWrite, Approval: contract.ApprovalAlways},
			},
		}
		rt := &bindingRuntime{fixtureRuntime: newFixtureRuntime()}
		f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt},
			&clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
				o.Tools = manifestTools{caps: caps}
				o.ConfirmPerson = func(a contract.Actor) bool { return strings.HasPrefix(a.CredentialID, "session:") }
			})
		DeferCleanup(func() { f.close() })
		return f, rt
	}

	It("applies with the binding of the chat that proposed it, when the browser confirms", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", args))
		Expect(err).NotTo(HaveOccurred())
		Expect(p.AwaitsPerson).To(BeTrue())

		// The browser confirm carries the plain request context: no chat.
		receipt, err := f.broker.ConfirmBound(ctx, session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(receipt.State).To(Equal(contract.ReceiptCommitted))
		Expect(rt.bound).To(Equal([]bool{true}), "the apply must keep the chat fence of the preview")
		Expect(rt.seen).To(Equal([]hostops.Binding{chatOf}))
	})

	It("keeps the binding of the proposing chat over one the confirming caller carries", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(hostops.WithBinding(ctx, chatOf), owner, f.request(key, "op-1", "write", args))
		Expect(err).NotTo(HaveOccurred())
		other := hostops.Binding{Principal: "owner", ChatID: "plain-chat"}
		_, err = f.broker.ConfirmBound(hostops.WithBinding(ctx, other), session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.seen).To(Equal([]hostops.Binding{chatOf}))
	})

	It("applies without a binding a proposal that no chat made", func() {
		f, rt := open()
		key := f.create(owner)
		p, err := f.broker.Propose(ctx, owner, f.request(key, "op-1", "write", args))
		Expect(err).NotTo(HaveOccurred())
		_, err = f.broker.ConfirmBound(ctx, session("owner"), "op-1", p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rt.bound).To(Equal([]bool{false}))
	})
})
