package studio_test

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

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
