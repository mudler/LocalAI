// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/testutil"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a stream opened while a tool call runs", func() {
	ctx := context.Background()

	startCall := func(h *studiotest.GateHarness, id string) {
		h.Env().Emit(session.Event{Kind: session.KindToolStart, IDs: []string{id}, Tool: &session.ToolEvent{Name: "bash", Summary: "ls"}})
	}
	report := func(h *studiotest.GateHarness, id, msg string) {
		h.Env().Emit(session.NewToolProgress(id, &session.ToolProgress{Message: msg}))
	}
	// running starts a turn that stays open, with the call "a" done, the call
	// "b" running with a status, and waits until both reached the stream.
	running := func(svc *studio.Service, h *studiotest.GateHarness) string {
		GinkgoHelper()
		id := create(svc, alice)
		firstText(svc, h, id)
		live, cancel, err := svc.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		startCall(h, "a")
		h.Env().Emit(session.Event{Kind: session.KindToolEnd, IDs: []string{"a"}, Tool: &session.ToolEvent{Name: "bash", OK: true}})
		startCall(h, "b")
		report(h, "b", "Preparing files (2s)")
		report(h, "b", "Preparing files (4s)")
		for {
			if e := recv(live); e.Kind == session.KindToolProgress && e.Tool.Progress.Message == "Preparing files (4s)" {
				return id
			}
		}
	}
	open := func(svc *studio.Service, id, after string) <-chan session.Event {
		GinkgoHelper()
		ch, cancel, err := svc.EventsAfter(ctx, alice, id, after)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cancel)
		return ch
	}
	expectRunningCall := func(got <-chan session.Event) {
		GinkgoHelper()
		start, progress := recv(got), recv(got)
		Expect(start.Kind).To(Equal(session.KindToolStart))
		Expect(start.IDs).To(Equal([]string{"b"}))
		Expect(start.ID).To(BeEmpty(), "a copy must not move the client's resume point")
		Expect(progress.Kind).To(Equal(session.KindToolProgress))
		Expect(progress.IDs).To(Equal([]string{"b"}))
		Expect(progress.ID).To(BeEmpty())
		Expect(progress.Tool.Progress.Message).To(Equal("Preparing files (4s)"))
		none(got)
	}

	It("gives the running call and its latest status, then the live events", func() {
		svc, h := heldService(nil)
		id := running(svc, h)
		got := open(svc, id, "")
		expectRunningCall(got)
		report(h, "b", "Preparing files (6s)")
		Expect(recv(got).Tool.Progress.Message).To(Equal("Preparing files (6s)"))
		h.End <- struct{}{}
		drain(got, session.KindTurnEnd)
		idle(svc, alice, id)
		none(open(svc, id, ""))
	})

	It("gives it after a resync too", func() {
		svc, h := heldService(nil)
		id := running(svc, h)
		got := open(svc, id, "other.3")
		Expect(recv(got).Kind).To(Equal(session.KindResync))
		expectRunningCall(got)
		h.End <- struct{}{}
		idle(svc, alice, id)
	})

	It("asks the frontend that runs the turn", func() {
		net := testutil.NewFakeBus()
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		a, ha := replica(net, st, "instance-a")
		b, _ := replica(net, st, "instance-b")
		id := running(a, ha)
		expectRunningCall(open(b, id, ""))
		ha.End <- struct{}{}
		idle(a, alice, id)
	})
})
