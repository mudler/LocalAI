// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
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
		Expect(emit(h, emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		Expect(t.levels).To(HaveLen(1))
	})

	It("drops the event of an add-on its owner may not use, and tells the add-on nothing", func() {
		access.set("calendar", connectors.ErrForbidden)
		Expect(emit(h, emitCall())).To(Succeed())
		Expect(t.levels).To(BeEmpty(), "no trigger hears of it")
		Consistently(m.count, 100*time.Millisecond).Should(BeZero(), "no subscriber gets it")
	})

	It("takes nothing when the check cannot answer for the source", func() {
		access.set("calendar", errStore)
		Expect(emit(h, emitCall())).To(MatchError(errStore))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("delivers nothing to a subscriber the owner may not use", func() {
		access.set("notes", connectors.ErrForbidden)
		Expect(emit(h, emitCall())).To(Succeed())
		Expect(t.levels).To(HaveLen(1), "the owner's own triggers still hear of it")
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
		access.mu.Lock()
		defer access.mu.Unlock()
		Expect(access.asked).To(ContainElement("u1/notes"))
	})

	It("never delivers while the check cannot answer, and delivers once it answers", func() {
		access.set("notes", errStore)
		Expect(emit(h, emitCall())).To(Succeed())
		Consistently(m.count, 15*time.Millisecond).Should(BeZero())
		access.set("notes", nil)
		Eventually(m.count).Should(Equal(1))
	})

	It("stops the attempts of a delivery when the owner loses the subscriber between them", func() {
		m.deliver = func(context.Context) error {
			access.set("notes", connectors.ErrForbidden)
			return addonruntime.ErrNotSent
		}
		Expect(emit(h, emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		Consistently(m.count, 100*time.Millisecond).Should(Equal(1))
	})
})

var _ = Describe("events.emit and the reminders", func() {
	var (
		m     *fakeEventAddons
		t     *fakeEventTriggers
		store reminders.Store
		h     addonEvents
	)
	source := contract.EventDeclaration{Type: "notes.note.created", Lifecycle: contract.EventCreated, Key: "note.id", Title: "note.title",
		Anchor: &contract.EventAnchor{Time: "note.due"}, Recipients: "note.people"}
	removal := contract.EventDeclaration{Type: "notes.note.deleted", Lifecycle: contract.EventDeleted, Key: "note.id", Title: "note.title"}
	call := func() hostops.EmitCall {
		c := emitCall()
		c.AddonID, c.Type, c.ResourceID = "notes", source.Type, "r1"
		c.Payload = []byte(`{"note":{"id":"7","title":"Report","due":"2026-12-11T10:30:00Z","people":["u1"]}}`)
		return c
	}
	things := func() []reminders.Thing {
		GinkgoHelper()
		list, err := store.Things(context.Background(), "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	BeforeEach(func() {
		var err error
		store, err = reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		d := source
		m, t = &fakeEventAddons{decl: &d, sources: true}, &fakeEventTriggers{}
		h = emitHarness(m, t)
		in := &reminders.Ingest{Store: store}
		h.reminders = func() *reminders.Ingest { return in }
	})

	It("records the thing under the resource of the live call, and still tells the triggers", func() {
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(things()).To(HaveLen(1))
		Expect(t.levels).To(HaveLen(1))
		Eventually(m.count).Should(Equal(1))
	})

	It("keeps records on a server with no triggers", func() {
		h.triggers = func() eventTriggers { return nil }
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(things()).To(HaveLen(1))
	})

	It("answers skipped for a call with no resource", func() {
		c := call()
		c.ResourceID = ""
		Expect(h.Emit(context.Background(), c)).To(Equal(contract.RemindersSkipped))
		Expect(things()).To(BeEmpty())
	})

	It("answers skipped while the server keeps no reminders", func() {
		h.reminders = nil
		Expect(h.Emit(context.Background(), call())).To(Equal(contract.RemindersSkipped))
	})

	It("with state starts no watch, no automation and no delivery", func() {
		c := call()
		c.State = true
		Expect(h.Emit(context.Background(), c)).To(BeEmpty())
		Expect(things()).To(HaveLen(1))
		Expect(t.levels).To(BeEmpty())
		Expect(t.chains).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("with state refuses an add-on with no reminder source", func() {
		m.sources = false
		m.decl.Recipients = ""
		c := call()
		c.State = true
		_, err := h.Emit(context.Background(), c)
		Expect(err).To(MatchError(hostops.ErrBadRequest))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("removes the thing on a deleted event of an add-on with a reminder source", func() {
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		d := removal
		m.decl = &d
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(things()).To(BeEmpty())
	})

	It("leaves the records alone for a deleted event of an add-on with none", func() {
		d := removal
		m.decl, m.sources = &d, false
		h.reminders = func() *reminders.Ingest { Fail("asked for the records"); return nil }
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(t.levels).To(HaveLen(1))
	})

	It("writes nothing for an add-on its owner may not use", func() {
		h.access = func(context.Context, string, string) error { return connectors.ErrForbidden }
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(things()).To(BeEmpty())
	})

	It("refuses a report the records cannot take, and tells nobody", func() {
		c := call()
		c.Payload = []byte(`{"note":{"title":"no id"}}`)
		_, err := h.Emit(context.Background(), c)
		Expect(err).To(MatchError(hostops.ErrBadRequest))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("takes a report from a person without the chats feature, and starts no automation for them", func() {
		var asked []string
		h.chats = func(user string) bool { asked = append(asked, user); return false }
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(asked).To(Equal([]string{"u1"}))
		Expect(things()).To(HaveLen(1))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("starts no automation when nothing can say that the person has chats", func() {
		h.chats = nil
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		Expect(things()).To(HaveLen(1))
		Expect(t.levels).To(BeEmpty())
		Consistently(m.count, 100*time.Millisecond).Should(BeZero())
	})

	It("keeps nothing of a zero-retention call, and still removes on deleted", func() {
		c := call()
		c.Privacy = privacy.ZeroRetention
		Expect(h.Emit(context.Background(), c)).To(Equal(contract.RemindersSkipped))
		Expect(things()).To(BeEmpty())
		Expect(h.Emit(context.Background(), call())).To(BeEmpty())
		d := removal
		m.decl = &d
		Expect(h.Emit(context.Background(), c)).To(BeEmpty())
		Expect(things()).To(BeEmpty())
	})

	It("asks the local owner for no feature, as the host operation channel does", func() {
		h.chats = func(string) bool { return false }
		c := call()
		c.Mode = "local-owner"
		Expect(h.Emit(context.Background(), c)).To(BeEmpty())
		Expect(t.levels).To(HaveLen(1))
	})
})
