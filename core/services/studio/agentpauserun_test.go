// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

var _ = Describe("runs of a paused agent", func() {
	ctx := context.Background()

	blocked := func(hold chan struct{}) func(workspace.Actor, string) []studiotest.ToolStep {
		return func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Block: hold}, {Say: "done"}}
		}
	}
	pause := func(svc *studio.Service, id string) {
		_, err := svc.SetAgentPaused(ctx, alice, id, true)
		Expect(err).NotTo(HaveOccurred())
	}

	addonRig := func(hold chan struct{}) (*studio.Service, agents.Agent) {
		as, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, _ := newToolService(blocked(hold), func(d *studio.Deps) {
			d.Agents = as
			d.AddonRunPolicy = func(context.Context, string, string, string) (studio.AddonRunPolicy, bool, error) {
				return studio.AddonRunPolicy{AddonID: "notes"}, true, nil
			}
		})
		ag, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", RunsAtOnce: 1})
		Expect(err).NotTo(HaveOccurred())
		return svc, ag
	}
	in := func(ag agents.Agent, wait bool) studio.AddonRunInput {
		return studio.AddonRunInput{Delegation: "d1", AddonID: "notes", AgentID: ag.ID, Input: "x", Wait: wait}
	}

	It("refuses the run of an add-on and leaves no chat behind", func() {
		svc, ag := addonRig(make(chan struct{}))
		pause(svc, ag.ID)
		_, err := svc.StartAddonRun(ctx, alice, in(ag, true))
		Expect(err).To(MatchError(studio.ErrAgentPaused))
		chats, err := svc.List(ctx, alice, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(chats).To(BeEmpty())
	})

	It("ends the waiting run of an add-on with the code in the reason", func() {
		hold := make(chan struct{})
		defer close(hold)
		svc, ag := addonRig(hold)
		_, err := svc.StartAddonRun(ctx, alice, in(ag, true))
		Expect(err).NotTo(HaveOccurred())
		second, err := svc.StartAddonRun(ctx, alice, in(ag, true))
		Expect(err).NotTo(HaveOccurred())
		pause(svc, ag.ID)
		st, err := svc.AddonRun(ctx, alice, "d1", second)
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Running).To(BeFalse())
		Expect(st.Status).To(Equal("failed"))
		Expect(st.Reason).To(Equal("agent_paused: the agent is paused"))
	})

	It("records a waiting trigger run as skipped, not as a failure", func() {
		hold := make(chan struct{})
		defer close(hold)
		r := newTrigRig(blocked(hold))
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", RunsAtOnce: 1})
		Expect(err).NotTo(HaveOccurred())
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		sent(r.svc, alice, rec.ID, "take the place")
		tr := r.schedule(studio.TriggerInput{AgentID: ag.ID})
		r.due()
		until("the run to wait", func() bool {
			run := r.lastRun(tr.ID)
			w, err := r.svc.AgentWait(ctx, alice, run.ChatID)
			return run.ChatID != "" && err == nil && w != nil
		})
		pause(r.svc, ag.ID)
		run := r.waitEnded(tr.ID)
		Expect(run.Status).To(Equal(triggers.StatusSkipped))
		Expect(run.Reason).To(ContainSubstring("paused"))
	})

	It("is refused with the same error when a chat worker says so", func() {
		as, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		workers := &chatWorkers{reply: workerctl.ChatStartReply{Error: "no", Paused: true}}
		svc, _ := newToolService(blocked(nil), func(d *studio.Deps) { d.Agents, d.Workers = as, workers })
		ag, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		rec, err := svc.Create(ctx, alice, studio.CreateInput{AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		_, err = svc.SendBackground(ctx, alice, rec.ID, "go", nil)
		Expect(err).To(MatchError(studio.ErrAgentPaused))
		served := svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: alice, ChatID: rec.ID, Text: "go"})
		Expect(served.Paused).To(BeFalse(), "the agent is not paused here")
		idle(svc, alice, rec.ID)
		pause(svc, ag.ID)
		served = svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: alice, ChatID: rec.ID, Text: "go"})
		Expect(served.Paused).To(BeTrue())
	})

	It("stops the handover job of a paused agent for good", func() {
		sh, st := newShared(), connStore()
		hs, err := handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		r := newHandoverRig(sh, st, hs, func(_ workspace.Actor, text string) []studiotest.ToolStep {
			if text == "go" {
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"dig"}`}, {Say: "handed"}}
			}
			return []studiotest.ToolStep{{Say: "found"}}
		})
		parent := r.message(11, "go")
		j := r.job(parent)
		list, err := r.svc.Agents(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		for _, a := range list {
			if a.ID == j.AgentID {
				pause(r.svc, a.ID)
			}
		}
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		got := r.job(parent)
		Expect(got.State).To(Equal(handover.StateStopped))
		Expect(got.Reason).To(Equal("agent_paused"))
		Consistently(func() []string { return r.words(j.WorkerChat) }, 200*time.Millisecond).Should(BeEmpty())
	})
})
