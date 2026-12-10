package application

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeEventAddons is an add-on manager with one subscriber of every event.
type fakeEventAddons struct {
	mu        sync.Mutex
	delivered []contract.DeliveredEvent
	levels    []privacy.Level
	attempts  int
	deliver   func(context.Context) error
	// decl replaces the declaration of every type; sources says that the
	// add-on has a reminder source.
	decl    *contract.EventDeclaration
	sources bool
}

func (f *fakeEventAddons) HasReminderSources(context.Context, string) (bool, error) {
	return f.sources, nil
}

func (f *fakeEventAddons) DeclaredEvent(_ context.Context, _, typ string) (contract.EventDeclaration, bool, error) {
	if f.decl != nil {
		return *f.decl, true, nil
	}
	return contract.EventDeclaration{Type: typ, Lifecycle: contract.EventOccurred}, true, nil
}

func (f *fakeEventAddons) Subscribers(context.Context, string, string) ([]string, error) {
	return []string{"notes"}, nil
}

func (f *fakeEventAddons) Deliver(ctx context.Context, _ string, ev contract.DeliveredEvent) error {
	f.mu.Lock()
	f.attempts++
	f.delivered = append(f.delivered, ev)
	f.levels = append(f.levels, privacy.FromContext(ctx))
	f.mu.Unlock()
	if f.deliver != nil {
		return f.deliver(ctx)
	}
	return nil
}

func (f *fakeEventAddons) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func (f *fakeEventAddons) seenLevels() []privacy.Level {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]privacy.Level(nil), f.levels...)
}

type fakeEventTriggers struct {
	levels []privacy.Level
	err    error
	chain  contract.EventChain
	chains []contract.EventChain
}

func (f *fakeEventTriggers) ChainOfChat(context.Context, string, string) contract.EventChain {
	return f.chain
}

func (f *fakeEventTriggers) Emit(ctx context.Context, in studio.EmitInput) error {
	f.chains = append(f.chains, in.Chain)
	f.levels = append(f.levels, privacy.FromContext(ctx))
	return f.err
}

func emitHarness(m *fakeEventAddons, t *fakeEventTriggers) addonEvents {
	return addonEvents{
		addons:   func() eventAddons { return m },
		triggers: func() eventTriggers { return t },
		chats:    func(string) bool { return true },
		limiter:  &deliveryLimiter{},
		base:     context.Background(),
		runs:     &deliveryRuns{},
	}
}

// emit hands over a call whose answer a spec does not look at.
func emit(h addonEvents, c hostops.EmitCall) error {
	_, err := h.Emit(context.Background(), c)
	return err
}

func emitCall() hostops.EmitCall {
	return hostops.EmitCall{AddonID: "calendar", OwnerID: "u1", CredentialID: "c1", Mode: "named-user", Type: "calendar.event.created",
		DedupeKey: "1", Payload: json.RawMessage(`{}`)}
}

var _ = Describe("events.emit and the privacy of the call", func() {
	// The callback of the add-on has a context of its own, so the level comes
	// from the record of the live call.
	It("delivers nothing of a zero-retention call and hands the level to the triggers", func() {
		m, t := &fakeEventAddons{}, &fakeEventTriggers{}
		c := emitCall()
		c.Privacy = privacy.ZeroRetention
		Expect(emit(emitHarness(m, t), c)).To(Succeed())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
		Expect(t.levels).To(Equal([]privacy.Level{privacy.ZeroRetention}))
	})

	It("delivers a memory-off event at its level", func() {
		m, t := &fakeEventAddons{}, &fakeEventTriggers{}
		c := emitCall()
		c.Privacy = privacy.MemoryOff
		Expect(emit(emitHarness(m, t), c)).To(Succeed())
		Eventually(m.seenLevels).Should(Equal([]privacy.Level{privacy.MemoryOff}))
	})

	It("delivers nothing to an add-on that the owner of the event may not use", func() {
		m, t := &fakeEventAddons{}, &fakeEventTriggers{}
		h := emitHarness(m, t)
		var asked []string
		h.mayUse = func(_ context.Context, user, addonID string) bool {
			asked = append(asked, user+"/"+addonID)
			return false
		}
		Expect(emit(h, emitCall())).To(Succeed())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
		Expect(asked).To(Equal([]string{"u1/notes"}))
	})
})
