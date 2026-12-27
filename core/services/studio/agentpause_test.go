// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/jobs"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("a paused agent", func() {
	ctx := context.Background()
	ok := func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} }

	withAgents := func(d *studio.Deps) {
		as, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		d.Agents = as
	}
	toolSvc := func(script func(workspace.Actor, string) []studiotest.ToolStep, opts ...func(*studio.Deps)) (*studio.Service, *studiotest.ToolHarness) {
		return newToolService(script, append([]func(*studio.Deps){withAgents}, opts...)...)
	}
	saved := func(svc *studio.Service) agents.Agent {
		ag, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", Instructions: "x"})
		Expect(err).NotTo(HaveOccurred())
		return ag
	}
	chatOf := func(svc *studio.Service, ag agents.Agent) string {
		rec, err := svc.Create(ctx, alice, studio.CreateInput{AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		return rec.ID
	}
	pause := func(svc *studio.Service, id string, on bool) {
		ag, err := svc.SetAgentPaused(ctx, alice, id, on)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, ag.Paused).To(Equal(on))
	}
	paused := MatchError(studio.ErrAgentPaused)
	ran := func(svc *studio.Service, id string) {
		ExpectWithOffset(1, turn(svc, alice, id).Running).To(BeFalse())
		ExpectWithOffset(1, turn(svc, alice, id).Last).To(BeEmpty())
	}

	It("is paused and resumed by its owner only, and an edit keeps the flag", func() {
		r := newShareRig(ok)
		r.share(agents.Agent{ID: "a1", Name: "Shared", Model: "m"}, bob, policy.RoleUse)
		_, err := r.svc.SetAgentPaused(ctx, bob, "a1", true)
		Expect(err).To(MatchError(studio.ErrAgentNotOwner))
		_, err = r.svc.SetAgentPaused(ctx, carol, "a1", true)
		Expect(err).To(MatchError(agents.ErrNotFound))
		pause(r.svc, "a1", true)
		ag, err := r.svc.Agent(ctx, alice, "a1")
		Expect(err).NotTo(HaveOccurred())
		ag.Description, ag.Paused = "new", false
		ag, err = r.svc.SaveAgent(ctx, alice, ag)
		Expect(err).NotTo(HaveOccurred())
		Expect(ag.Paused).To(BeTrue())
	})

	It("is paused for every user of a shared agent", func() {
		r := newShareRig(ok)
		r.share(agents.Agent{ID: "a1", Name: "Shared", Model: "m"}, bob, policy.RoleUse)
		rec, err := r.svc.Create(ctx, bob, studio.CreateInput{AgentID: "a1"})
		Expect(err).NotTo(HaveOccurred())
		pause(r.svc, "a1", true)
		_, err = r.svc.Send(ctx, bob, rec.ID, "go")
		Expect(err).To(paused)
	})

	It("refuses a chat message, and takes it again once resumed", func() {
		svc, _ := toolSvc(ok)
		ag := saved(svc)
		id := chatOf(svc, ag)
		pause(svc, ag.ID, true)
		_, err := svc.Send(ctx, alice, id, "go")
		Expect(err).To(paused)
		_, err = svc.SendBackground(ctx, alice, id, "go", nil)
		Expect(err).To(paused)
		ran(svc, id)
		Expect(pendingTexts(svc, alice, id)).To(BeEmpty())
		pause(svc, ag.ID, false)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
	})

	It("lets the running turn finish and starts nothing after it", func() {
		hold := make(chan struct{})
		svc, h := toolSvc(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Block: hold}, {Say: "done"}}
		})
		ag := saved(svc)
		id := chatOf(svc, ag)
		sent(svc, alice, id, "first")
		sent(svc, alice, id, "second")
		pause(svc, ag.ID, true)
		_, err := svc.Send(ctx, alice, id, "third")
		Expect(err).To(paused)
		close(hold)
		idle(svc, alice, id)
		Expect(turn(svc, alice, id).Last).To(Equal(store.TurnDone))
		Consistently(func() int { return len(h.Sent(id)) }, 200*time.Millisecond).Should(BeNumerically("<=", 2))
		_, err = svc.SendNow(ctx, alice, id)
		Expect(err).To(Or(BeNil(), paused))
	})

	It("refuses to start a chat for a trigger, a connection, an add-on, a job or an automation", func() {
		svc, _ := toolSvc(ok)
		ag := saved(svc)
		pause(svc, ag.ID, true)
		for _, kind := range []string{session.OriginTrigger, session.OriginConnector, session.OriginAddon, session.OriginJob, session.OriginWorkflow} {
			_, err := svc.CreateAs(ctx, alice, studio.CreateInput{AgentID: ag.ID}, studio.Origin{Kind: kind, ID: "o1"})
			Expect(err).To(paused, kind)
		}
	})

	It("refuses regenerate and edit without cutting the transcript", func() {
		svc, _ := toolSvc(ok)
		ag := saved(svc)
		id := chatOf(svc, ag)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		before, err := svc.Messages(ctx, alice, id, 0, 100)
		Expect(err).NotTo(HaveOccurred())
		pause(svc, ag.ID, true)
		_, err = svc.Regenerate(ctx, alice, id)
		Expect(err).To(paused)
		_, err = svc.EditAndRerun(ctx, alice, id, before[0].Seq, "other")
		Expect(err).To(paused)
		_, err = svc.Resume(ctx, alice, id)
		Expect(err).To(paused)
		after, err := svc.Messages(ctx, alice, id, 0, 100)
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(HaveLen(len(before)))
	})

	It("refuses a goal, and pauses one that would go on", func() {
		hold := make(chan struct{})
		svc, _ := toolSvc(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Block: hold}, {Say: "done"}}
		}, func(d *studio.Deps) { d.GoalLimits = func() (int, int) { return 10, 1000 } })
		ag := saved(svc)
		id := chatOf(svc, ag)
		_, _, err := svc.SetGoal(ctx, alice, id, "write")
		Expect(err).NotTo(HaveOccurred())
		until("the first turn", func() bool { return turn(svc, alice, id).Running })
		pause(svc, ag.ID, true)
		close(hold)
		waitGoal(svc, id, session.GoalPaused)
		Expect(goalOf(svc, id).PausedBy).To(Equal(session.GoalPausedByAgent))
		_, err = svc.ResumeGoal(ctx, alice, id)
		Expect(err).To(paused)
		_, _, err = svc.SetGoal(ctx, alice, id, "other")
		Expect(err).To(paused)
	})

	It("does not start a run that waited in line", func() {
		hold := make(chan struct{})
		svc, h := toolSvc(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Block: hold}, {Say: "done"}}
		})
		ag, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", RunsAtOnce: 1})
		Expect(err).NotTo(HaveOccurred())
		a, b := chatOf(svc, ag), chatOf(svc, ag)
		sent(svc, alice, a, "first")
		Expect(sent(svc, alice, b, "second").Waiting).To(BeTrue())
		pause(svc, ag.ID, true)
		w, err := svc.AgentWait(ctx, alice, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(w).To(BeNil())
		close(hold)
		idle(svc, alice, a)
		Consistently(func() []string { return h.Sent(b) }, 200*time.Millisecond).Should(BeEmpty())
		Expect(pendingTexts(svc, alice, b)).To(Equal([]string{"second"}), "the person's words stay")
	})

	It("is not started as a sub-agent", func() {
		r := newAgentRig(savedAgentScript(`{"task":"check the draft","agent":"rev1"}`))
		r.save(agents.Agent{ID: "rev1", Name: "Reviewer", Model: "m"})
		pause(r.svc, "rev1", true)
		id := create(r.svc, alice)
		allowSavedAgents(r.svc, id)
		sent(r.svc, alice, id, "go")
		idle(r.svc, alice, id)
		res := r.h.ResultsFor("spawn_agent")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(paused)
		Expect(childrenOf(r.svc, alice, id)).To(BeEmpty())
	})

	It("skips a trigger firing with the reason, keeps the trigger on and does not catch up", func() {
		r := newTrigRig(ok)
		ag := saved(r.svc)
		tr := r.schedule(studio.TriggerInput{AgentID: ag.ID})
		pause(r.svc, ag.ID, true)
		r.due()
		run := r.waitEnded(tr.ID)
		Expect(run.Status).To(Equal(triggers.StatusSkipped))
		Expect(run.Reason).To(ContainSubstring("agent is paused"))
		Expect(run.ChatID).To(BeEmpty())
		got, err := r.host.GetTrigger(ctx, alice, tr.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Enabled).To(BeTrue())
		pause(r.svc, ag.ID, false)
		r.pass()
		Expect(r.lastRun(tr.ID).ID).To(Equal(run.ID))
	})

	It("skips the run of a loop with the reason, and keeps the loop", func() {
		r := newLoopRig(ok, studio.LoopOptions{}, withAgents)
		ag := saved(r.svc)
		chat := chatOf(r.svc, ag)
		l := r.start(chat, "1h", "check")
		pause(r.svc, ag.ID, true)
		r.sh.clock.Advance(2 * time.Hour)
		r.pass()
		got := r.settled(l.ID)
		Expect(got.State).To(Equal(loops.StateActive))
		Expect(got.Failures).To(BeZero())
		Expect(got.Reason).To(ContainSubstring("agent is paused"))
		Expect(got.Next).To(BeTemporally(">", r.sh.clock.Now()))
		Expect(r.runs(chat)).To(BeZero())
	})

	It("refuses an agent job", func() {
		svc, _ := toolSvc(ok)
		st, err := jobs.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewJobs(svc, studio.JobOptions{Store: st, Webhooks: &fakeWebhooks{}, Clock: time.Now, AllowPrivate: func() bool { return false }})
		Expect(err).NotTo(HaveOccurred())
		svc.SetJobs(host)
		DeferCleanup(host.Close)
		r := &jobRig{svc: svc, host: host}
		ag := saved(svc)
		task := r.task(studio.TaskInput{AgentID: ag.ID})
		pause(svc, ag.ID, true)
		_, err = host.Execute(ctx, alice, task.ID, studio.RunRequest{Params: map[string]string{"topic": "x"}})
		Expect(err).To(paused)
	})

	It("answers a messaging sender that the agent is paused", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("Hello."), nil)
		r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		bot.say(1, 11, "Ada", "ada", "hi")
		waitFor("the answer", func() bool { return len(bot.answers()) == 1 })
		pause(r.svc, r.agentID(), true)
		bot.say(2, 11, "Ada", "ada", "again")
		waitFor("the refusal", func() bool { return len(bot.answers()) == 2 })
		Expect(strings.ToLower(bot.answers()[1])).To(ContainSubstring("paused"))
	})
})
