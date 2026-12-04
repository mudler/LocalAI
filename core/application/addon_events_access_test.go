// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
)

// eventAccess is a per-user add-on access check that answers per add-on, and
// records what it was asked.
type eventAccess struct {
	mu     sync.Mutex
	answer map[string]error
	asked  []string
}

func (a *eventAccess) check(_ context.Context, user, addonID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, user+"/"+addonID)
	return a.answer[addonID]
}

func (a *eventAccess) set(addonID string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answer[addonID] = err
}

var _ = Describe("events.emit and the per-user add-on access", func() {
	var (
		m      *fakeEventAddons
		t      *fakeEventTriggers
		access *eventAccess
		h      addonEvents
	)
	errStore := errors.New("the permissions store is down")
	BeforeEach(func() {
		saved := deliveryBackoff
		DeferCleanup(func() { deliveryBackoff = saved })
		deliveryBackoff = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
		m, t, access = &fakeEventAddons{}, &fakeEventTriggers{}, &eventAccess{answer: map[string]error{}}
		h = emitHarness(m, t)
		h.access = access.check
	})

	It("delivers to a subscriber the owner may use", func() {
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		Expect(t.levels).To(HaveLen(1))
	})

	It("drops the event of an add-on its owner may not use, and tells the add-on nothing", func() {
		access.set("calendar", connectors.ErrForbidden)
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Expect(t.levels).To(BeEmpty(), "no trigger hears of it")
		Consistently(m.count, 100*time.Millisecond).Should(BeZero(), "no subscriber gets it")
	})

	It("takes nothing when the check cannot answer for the source", func() {
		access.set("calendar", errStore)
		Expect(h.Emit(context.Background(), emitCall())).To(MatchError(errStore))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("delivers nothing to a subscriber the owner may not use", func() {
		access.set("notes", connectors.ErrForbidden)
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Expect(t.levels).To(HaveLen(1), "the owner's own triggers still hear of it")
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
		access.mu.Lock()
		defer access.mu.Unlock()
		Expect(access.asked).To(ContainElement("u1/notes"))
	})

	It("never delivers while the check cannot answer, and delivers once it answers", func() {
		access.set("notes", errStore)
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Consistently(m.count, 15*time.Millisecond).Should(BeZero())
		access.set("notes", nil)
		Eventually(m.count).Should(Equal(1))
	})

	It("stops the attempts of a delivery when the owner loses the subscriber between them", func() {
		m.deliver = func(context.Context) error {
			access.set("notes", connectors.ErrForbidden)
			return addonruntime.ErrNotSent
		}
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		Consistently(m.count, 100*time.Millisecond).Should(Equal(1))
	})
})
