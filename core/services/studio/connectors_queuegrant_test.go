package studio_test

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// takeInAdd runs a hook right after the store has a waiting message and before
// the service returns, as a turn taking the message just then would.
type takeInAdd struct {
	store.Store
	mu   sync.Mutex
	hook func(p store.Pending)
}

func (t *takeInAdd) AddPendingFrom(ctx context.Context, principal, chatID, text string, sender *session.Sender) (store.Pending, error) {
	pend, err := t.Store.AddPendingFrom(ctx, principal, chatID, text, sender)
	t.mu.Lock()
	h := t.hook
	t.mu.Unlock()
	if err == nil && h != nil {
		h(pend)
	}
	return pend, err
}

var _ = Describe("a message that a turn takes while it is being queued", func() {
	It("is taken with the grant of its sender, and nothing is kept for it afterwards", func() {
		var wrap *takeInAdd
		f := newFrontends(func(s store.Store) store.Store { wrap = &takeInAdd{Store: s}; return wrap })
		ctx := context.Background()
		id := create(f.a, alice)
		high := studio.HeldGrantView{Senders: []string{"U1"}, Caps: []string{contract.CapMemoryWrite}, Paired: true}
		_, _, e := f.a.ServeStartForTest(ctx, alice, id, "one", "U1", high)
		Expect(e).To(BeEmpty())
		until("the first turn", func() bool { return len(f.ha.Sent()) == 1 })

		var carried studio.HeldGrantView
		var fromConnector bool
		wrap.mu.Lock()
		wrap.hook = func(p store.Pending) {
			carried, fromConnector = f.a.CarriedForTest(id, p)
			_, err := f.st.TakePending(ctx, alice, id) // the take, before the grant has the message ID
			Expect(err).NotTo(HaveOccurred())
		}
		wrap.mu.Unlock()
		_, _, e = f.a.ServeStartForTest(ctx, alice, id, "two", "U1", high)
		Expect(e).To(BeEmpty())

		Expect(fromConnector).To(BeTrue())
		Expect(carried.Caps).To(Equal(high.Caps), "the turn that took it holds the grant of its sender")
		Expect(carried.Paired).To(BeTrue())
		Expect(f.a.WaitingGrantsForTest(id)).To(BeZero(), "the grant of a message that left the queue is dropped")

		f.ha.Gate <- struct{}{}
		time.Sleep(10 * time.Millisecond)
	})
})
