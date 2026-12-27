package studio_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
)

// holdMsg holds a waiting message as its editor does and returns the hold.
func holdMsg(svc *studio.Service, conv, id string) string {
	GinkgoHelper()
	h, err := svc.HoldPending(context.Background(), alice, conv, id, "", false)
	Expect(err).NotTo(HaveOccurred())
	Expect(h.ID).NotTo(BeEmpty())
	return h.ID
}

var _ = Describe("a waiting message that is being edited", func() {
	ctx := context.Background()
	still := 200 * time.Millisecond // long enough for a start that must not come

	// started has a chat whose first turn runs, and the messages that wait.
	started := func(h *studiotest.GateHarness, svc *studio.Service, waiting ...string) (string, []string) {
		GinkgoHelper()
		id := create(svc, alice)
		sent(svc, alice, id, "start")
		until("the harness to get the message", func() bool { return len(h.Sent()) >= 1 })
		var ids []string
		for _, w := range waiting {
			ids = append(ids, sent(svc, alice, id, w).PendingID)
		}
		return id, ids
	}
	idleChat := func(svc *studio.Service, id string) {
		GinkgoHelper()
		until("the turn to end", func() bool { return !turn(svc, alice, id).Running })
	}

	It("keeps its place: what is before it goes on, and what is after it waits", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "one", "tow", "three")
		hold := holdMsg(svc, id, ids[1])
		h.Gate <- struct{}{}
		until("the first message to be taken", func() bool { return len(h.Delivered()) == 1 })
		Expect(h.Delivered()[0]).To(Equal([]string{"one"}))
		idleChat(svc, id)
		Consistently(h.Sent, still).Should(HaveLen(1), "a turn started without the edit")
		Expect(pendingTexts(svc, alice, id)).To(Equal([]string{"tow", "three"}))

		Expect(svc.EditPending(ctx, alice, id, ids[1], "two", hold)).To(Succeed())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("two\n\nthree"))
	})

	It("reaches the running turn once the edit ends", func() {
		h := studiotest.NewGateHarness()
		h.End = make(chan struct{}, 8)
		svc := newService(h)
		id, ids := started(h, svc, "typo")
		hold := holdMsg(svc, id, ids[0])
		h.Gate <- struct{}{}
		until("the request to pass", func() bool { return h.Boundaries() == 1 })
		Expect(h.Delivered()).To(BeEmpty())
		Expect(svc.EditPending(ctx, alice, id, ids[0], "fixed", hold)).To(Succeed())
		Expect(h.Sent()).To(HaveLen(1), "the turn still runs")
		h.End <- struct{}{}
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("fixed"))
	})

	It("goes as it was when the edit is dropped", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "as it was")
		hold := holdMsg(svc, id, ids[0])
		h.Gate <- struct{}{}
		idleChat(svc, id)
		Expect(svc.ReleasePending(ctx, alice, id, ids[0], "not the hold")).To(Succeed())
		Consistently(h.Sent, still).Should(HaveLen(1))
		Expect(svc.ReleasePending(ctx, alice, id, ids[0], hold)).To(Succeed())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("as it was"))
	})

	It("lets the messages behind it go when it is removed", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "drop", "keep")
		holdMsg(svc, id, ids[0])
		h.Gate <- struct{}{}
		idleChat(svc, id)
		Expect(svc.CancelPending(ctx, alice, id, ids[0])).To(Succeed())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("keep"))
	})

	It("goes by itself when its editor is gone, and not while the editor renews", func() {
		DeferCleanup(studio.PendingHoldForTest(400 * time.Millisecond))
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "left open")
		hold := holdMsg(svc, id, ids[0])
		h.Gate <- struct{}{}
		idleChat(svc, id)
		for range 8 {
			time.Sleep(100 * time.Millisecond)
			_, err := svc.HoldPending(ctx, alice, id, ids[0], hold, false)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(h.Sent()).To(HaveLen(1), "a renewed hold lapsed")
		until("the turn after the hold lapsed", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("left open"))
	})

	It("waits for the person after a stop, before and after the edit", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "typo")
		hold := holdMsg(svc, id, ids[0])
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		idleChat(svc, id)
		Expect(svc.EditPending(ctx, alice, id, ids[0], "fixed", hold)).To(Succeed())
		Consistently(h.Sent, still).Should(HaveLen(1), "saving an edit sent a message on hold")
		Expect(svc.SendNow(ctx, alice, id)).To(BeFalse())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("fixed"))
	})

	It("is sent by Send now when the edit ends, not before", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "typo", "after")
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		idleChat(svc, id)
		hold := holdMsg(svc, id, ids[0])
		Expect(svc.SendNow(ctx, alice, id)).To(BeTrue(), "held")
		Consistently(h.Sent, still).Should(HaveLen(1))
		Expect(svc.EditPending(ctx, alice, id, ids[0], "fixed", hold)).To(Succeed())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("fixed\n\nafter"))
	})

	It("is not started by a Send now that a Stop came after", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "typo")
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		idleChat(svc, id)
		hold := holdMsg(svc, id, ids[0])
		Expect(svc.SendNow(ctx, alice, id)).To(BeTrue())
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		Expect(svc.ReleasePending(ctx, alice, id, ids[0], hold)).To(Succeed())
		Consistently(h.Sent, still).Should(HaveLen(1))
	})

	It("is not overtaken by a new message, also after a stop", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "typo")
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		idleChat(svc, id)
		hold := holdMsg(svc, id, ids[0])
		r := sent(svc, alice, id, "new")
		Expect(r.Started).To(BeFalse())
		Expect(r.PendingID).NotTo(BeEmpty())
		Consistently(h.Sent, still).Should(HaveLen(1))
		Expect(svc.EditPending(ctx, alice, id, ids[0], "fixed", hold)).To(Succeed())
		until("the next turn", func() bool { return len(h.Sent()) == 2 })
		Expect(h.Sent()[1]).To(Equal("fixed\n\nnew"))
	})

	It("cannot be held once the model has it", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "gone")
		h.Gate <- struct{}{}
		idleChat(svc, id)
		_, err := svc.HoldPending(ctx, alice, id, ids[0], "", false)
		Expect(err).To(MatchError(store.ErrDelivered))
	})

	It("is held by one editor at a time, for its owner only", func() {
		h := studiotest.NewGateHarness()
		svc := newService(h)
		id, ids := started(h, svc, "typo")
		holdMsg(svc, id, ids[0])
		_, err := svc.HoldPending(ctx, alice, id, ids[0], "", false)
		Expect(err).To(MatchError(store.ErrHeld))
		Expect(svc.EditPending(ctx, alice, id, ids[0], "x", "")).To(MatchError(store.ErrHeld))
		_, err = svc.HoldPending(ctx, "bob", id, ids[0], "", false)
		Expect(err).To(MatchError(session.ErrNotFound))
	})

	It("holds on every frontend, and any of them goes on after it", func() {
		f := newFrontends(nil)
		id := create(f.a, alice)
		sent(f.a, alice, id, "start")
		until("frontend A to run the turn", func() bool { return len(f.ha.Sent()) == 1 })
		m := sent(f.b, alice, id, "typo").PendingID
		events, cancel, err := f.a.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		hold := holdMsg(f.b, id, m)
		Eventually(events, 10*time.Second).Should(Receive(HaveField("Kind", session.KindPending)), "a page on A hears of the edit on B")
		f.ha.Gate <- struct{}{}
		idleChat(f.a, id)
		Consistently(func() int { return len(f.ha.Sent()) + len(f.hb.Sent()) }, still).Should(Equal(1))
		Expect(f.ha.Delivered()).To(BeEmpty())
		Expect(f.b.EditPending(ctx, alice, id, m, "fixed", hold)).To(Succeed())
		until("frontend B to run the next turn", func() bool { return len(f.hb.Sent()) == 1 })
		Expect(f.hb.Sent()[0]).To(Equal("fixed"))
	})

	It("is not lost with the frontend that gave the hold", func() {
		DeferCleanup(studio.PendingHoldForTest(300 * time.Millisecond))
		f := newFrontends(nil)
		id := create(f.a, alice)
		sent(f.a, alice, id, "start")
		until("frontend A to run the turn", func() bool { return len(f.ha.Sent()) == 1 })
		m := sent(f.b, alice, id, "left open").PendingID
		holdMsg(f.b, id, m)
		Expect(f.b.Close(ctx)).To(Succeed())
		f.ha.Gate <- struct{}{}
		idleChat(f.a, id)
		Expect(f.a.SweepHolds(ctx)).To(Equal(0), "the hold is live")
		time.Sleep(600 * time.Millisecond)
		Expect(f.ha.Sent()).To(HaveLen(1))
		Expect(f.a.SweepHolds(ctx)).To(Equal(1))
		until("the next turn", func() bool { return len(f.ha.Sent()) == 2 })
		Expect(f.ha.Sent()[1]).To(Equal("left open"))
		Expect(f.a.SweepHolds(ctx)).To(Equal(0))
	})
})
