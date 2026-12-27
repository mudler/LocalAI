package studio_test

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// hookedStore lets a spec hold the line pass and the claims at a chosen point.
type hookedStore struct {
	store.Store
	armed        atomic.Bool
	beforeLine   func()
	afterClaimOf func(chatID string, err error)
}

func (s *hookedStore) WaitLine(ctx context.Context, agent string) ([]store.Waiter, error) {
	if s.armed.Load() && agent == "" && s.beforeLine != nil {
		s.beforeLine()
	}
	return s.Store.WaitLine(ctx, agent)
}

func (s *hookedStore) ClaimTurnFor(ctx context.Context, p, chatID, runID string, l store.RunLimits) error {
	err := s.Store.ClaimTurnFor(ctx, p, chatID, runID, l)
	if s.armed.Load() && s.afterClaimOf != nil {
		s.afterClaimOf(chatID, err)
	}
	return err
}

// An agent may run as many runs at once as its owner set (Runs at once) and the
// server allows. A run over the limit waits in line, up to a number of runs and
// a time, and starts by itself when a place is free.
var _ = Describe("the runs at once of an agent", func() {
	ctx := context.Background()

	type limitRig struct {
		*mcpConnRig
		server int
		hold   chan struct{}
	}
	newLimitRig := func(server int) *limitRig {
		x := &limitRig{server: server, hold: make(chan struct{})}
		x.mcpConnRig = newMCPConnRigWith(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Block: x.hold}, {Say: "done"}}
		}, newFakeMCPConnectors(), func(d *studio.Deps) {
			d.AgentRunsAtOnce = func() int { return x.server }
		}, lookupFn())
		return x
	}
	saveAgent := func(x *limitRig, atOnce int) agents.Agent {
		ag, err := x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", Instructions: "x", RunsAtOnce: atOnce})
		Expect(err).NotTo(HaveOccurred())
		return ag
	}
	chatOf := func(x *limitRig, ag agents.Agent) string {
		rec, err := x.svc.Create(ctx, alice, studio.CreateInput{AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		return rec.ID
	}

	It("runs what fits, and keeps the next message in line with its place", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b, c := chatOf(x, ag), chatOf(x, ag), chatOf(x, ag)
		res, err := x.svc.Send(ctx, alice, a, "go")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Started).To(BeTrue())
		Expect(res.Waiting).To(BeFalse())
		for _, id := range []string{b, c} {
			res, err = x.svc.Send(ctx, alice, id, "go")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Started).To(BeFalse())
			Expect(res.Waiting).To(BeTrue())
		}
		wb, err := x.svc.AgentWait(ctx, alice, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(wb.Place).To(Equal(1))
		Expect(wb.Going).To(Equal(1))
		Expect(wb.Limit).To(Equal(1))
		Expect(wb.Scope).To(Equal(studio.WaitScopeAgent))
		wc, err := x.svc.AgentWait(ctx, alice, c)
		Expect(err).NotTo(HaveOccurred())
		Expect(wc.Place).To(Equal(2))
		close(x.hold)
		// The line moves by itself: both end up done.
		for _, id := range []string{a, b, c} {
			idle(x.svc, alice, id)
		}
	})

	It("keeps the place in line of a chat whose message is being edited, and lets the others go", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b, c := chatOf(x, ag), chatOf(x, ag), chatOf(x, ag)
		sent(x.svc, alice, a, "go")
		m := sent(x.svc, alice, b, "typo").PendingID
		sent(x.svc, alice, c, "go")
		hold := holdMsg(x.svc, b, m)
		close(x.hold)
		idle(x.svc, alice, a)
		until("the chat behind it to run", func() bool { return turn(x.svc, alice, c).Last == store.TurnDone })
		w, err := x.svc.AgentWait(ctx, alice, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(w).NotTo(BeNil(), "the chat lost its place")
		Expect(w.Place).To(Equal(1))
		Expect(turn(x.svc, alice, b).Last).To(BeEmpty())
		Expect(x.svc.EditPending(ctx, alice, b, m, "fixed", hold)).To(Succeed())
		until("the edited message to run", func() bool { return turn(x.svc, alice, b).Last == store.TurnDone })
		Expect(x.h.Sent(b)).To(Equal([]string{"fixed"}))
	})

	It("does not start after an edit what the person took out of the line", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b := chatOf(x, ag), chatOf(x, ag)
		sent(x.svc, alice, a, "go")
		m := sent(x.svc, alice, b, "typo").PendingID
		hold := holdMsg(x.svc, b, m)
		close(x.hold)
		idle(x.svc, alice, a)
		Expect(x.svc.StopWaiting(ctx, alice, b)).To(Succeed())
		Expect(x.svc.EditPending(ctx, alice, b, m, "fixed", hold)).To(Succeed())
		Consistently(func() bool { return turn(x.svc, alice, b).Running }, 200*time.Millisecond).Should(BeFalse())
		Expect(pendingTexts(x.svc, alice, b)).To(Equal([]string{"fixed"}))
	})

	// hookedRig has an agent that runs one at a time, a running chat a whose
	// turn ends when "first" is closed, and a chat b in line.
	hookedRig := func() (x *limitRig, st *hookedStore, a, b string, endA func()) {
		first := make(chan struct{})
		st = &hookedStore{}
		x = &limitRig{mcpConnRig: newMCPConnRigWith(func(_ workspace.Actor, text string) []studiotest.ToolStep {
			if text == "first" {
				return []studiotest.ToolStep{{Block: first}, {Say: "done"}}
			}
			return []studiotest.ToolStep{{Say: "done"}}
		}, newFakeMCPConnectors(), func(d *studio.Deps) {
			st.Store, d.Store = d.Store, st
		}, lookupFn())}
		ag := saveAgent(x, 1)
		a, b = chatOf(x, ag), chatOf(x, ag)
		sent(x.svc, alice, a, "first")
		Expect(sent(x.svc, alice, b, "second").Waiting).To(BeTrue())
		return x, st, a, b, func() { close(first) }
	}

	It("offers a place that frees up while the line is being walked", func() {
		x, st, a, b, endA := hookedRig()
		reached, release := make(chan struct{}), make(chan struct{})
		var held atomic.Bool
		st.afterClaimOf = func(chatID string, err error) {
			if chatID == b && errors.Is(err, store.ErrAgentBusy) && held.CompareAndSwap(false, true) {
				close(reached)
				<-release
			}
		}
		st.armed.Store(true)
		// The end of a chat with no agent starts a pass over the line. The pass
		// finds b still without a place and stops there.
		sent(x.svc, alice, create(x.svc, alice), "other")
		Eventually(reached, 10*time.Second).Should(BeClosed())
		// The place frees up before that pass is over.
		endA()
		idle(x.svc, alice, a)
		close(release)

		idle(x.svc, alice, b)
	})

	It("offers the place again after a claim that found nothing to run", func() {
		x, st, a, b, endA := hookedRig()
		// When a turn ends, its chat claims once more to take late messages. Hold
		// the pass until that claim has the place, and the claim until the pass
		// has been refused.
		claimed, refused := make(chan struct{}), make(chan struct{})
		var holding, told atomic.Bool
		st.beforeLine = func() { <-claimed }
		st.afterClaimOf = func(chatID string, err error) {
			switch {
			case chatID == a && err == nil && holding.CompareAndSwap(false, true):
				close(claimed)
				<-refused
			case chatID == b && errors.Is(err, store.ErrAgentBusy) && told.CompareAndSwap(false, true):
				close(refused)
			}
		}
		st.armed.Store(true)
		endA()

		idle(x.svc, alice, b)
	})

	It("lets the lower of the agent and the server limit decide", func() {
		x := newLimitRig(8)
		ag := saveAgent(x, 5)
		x.server = 1 // an administrator lowered the limit after the agent was saved
		a, b := chatOf(x, ag), chatOf(x, ag)
		_, err := x.svc.Send(ctx, alice, a, "go")
		Expect(err).NotTo(HaveOccurred())
		res, err := x.svc.Send(ctx, alice, b, "go")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Waiting).To(BeTrue())
		w, err := x.svc.AgentWait(ctx, alice, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Scope).To(Equal(studio.WaitScopeServer))
		Expect(w.Limit).To(Equal(1))
		close(x.hold)
	})

	It("takes a chat out of the line when the person stops waiting", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b := chatOf(x, ag), chatOf(x, ag)
		_, _ = x.svc.Send(ctx, alice, a, "go")
		_, err := x.svc.Send(ctx, alice, b, "go")
		Expect(err).NotTo(HaveOccurred())
		Expect(x.svc.StopWaiting(ctx, alice, b)).To(Succeed())
		w, err := x.svc.AgentWait(ctx, alice, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(w).To(BeNil())
		close(x.hold)
		idle(x.svc, alice, a)
		// The message stays; it did not start.
		Expect(turn(x.svc, alice, b).Running).To(BeFalse())
	})

	It("refuses a run when the line is full, in plain words that name the agent", func() {
		DeferCleanup(studio.WaitingRunsMaxForTest(1))
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b, c := chatOf(x, ag), chatOf(x, ag), chatOf(x, ag)
		_, _ = x.svc.Send(ctx, alice, a, "go")
		res, err := x.svc.Send(ctx, alice, b, "go")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Waiting).To(BeTrue())
		_, err = x.svc.Send(ctx, alice, c, "go")
		Expect(errors.Is(err, studio.ErrAgentQueueFull)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("Researcher"))
		close(x.hold)
	})

	It("gives up a run that waited too long, and does not count it in the line", func() {
		DeferCleanup(studio.AgentWaitTimeoutForTest(150 * time.Millisecond))
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b := chatOf(x, ag), chatOf(x, ag)
		_, _ = x.svc.Send(ctx, alice, a, "go")
		_, err := x.svc.Send(ctx, alice, b, "go")
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool {
			w, err := x.svc.AgentWait(ctx, alice, b)
			return err == nil && w != nil && w.TimedOut
		}, 3*time.Second, 25*time.Millisecond).Should(BeTrue())
		// The lapsed run is not started when a place frees up.
		close(x.hold)
		idle(x.svc, alice, a)
		n, err := x.svc.SweepWaitLine(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(0))
		Expect(turn(x.svc, alice, b).Running).To(BeFalse())
	})

	It("refuses at once, naming the agent, when a caller does not take a wait", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 1)
		a, b := chatOf(x, ag), chatOf(x, ag)
		_, _ = x.svc.Send(ctx, alice, a, "go")
		_, err := x.svc.SendBackground(studio.WithNoWaitForTest(ctx), alice, b, "go", nil)
		var busy *studio.AgentBusyError
		Expect(errors.As(err, &busy)).To(BeTrue())
		Expect(busy.Text).To(ContainSubstring("1 of 1 runs of Researcher are active"))
		w, werr := x.svc.AgentWait(ctx, alice, b)
		Expect(werr).NotTo(HaveOccurred())
		Expect(w).To(BeNil(), "a refused run does not wait")
		close(x.hold)
	})

	It("does not limit an agent that has no limit", func() {
		x := newLimitRig(0)
		ag := saveAgent(x, 0)
		for i := 0; i < 4; i++ {
			res, err := x.svc.Send(ctx, alice, chatOf(x, ag), "go")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Started).To(BeTrue())
		}
		close(x.hold)
	})
})
