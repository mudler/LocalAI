package studio_test

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("an agent step that asks before a call", func() {
	ctx := context.Background()
	const bash = "addon__sandbox__bash"
	const args = `{"command":"rm old.txt"}`

	// The agent calls bash; when it is told the call was approved, it calls
	// it again and ends.
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		if strings.Contains(text, "approved your call") {
			return []studiotest.ToolStep{{Tool: bash, Args: args}, {Say: "Removed."}}
		}
		return []studiotest.ToolStep{{Tool: bash, Args: args}, {Say: "I asked to remove the file."}}
	}
	cfg := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		Expect(err).NotTo(HaveOccurred())
		return raw
	}
	type callRig struct {
		r   *trigRig
		st  wfstore.Store
		off bool
	}
	host := func(cr *callRig) *studio.Workflows {
		w, err := studio.NewWorkflows(cr.r.svc, studio.WorkflowOptions{Store: cr.st, Tick: time.Hour, Clock: cr.r.sh.clock,
			ApprovalsOff: func() bool { return cr.off }})
		Expect(err).NotTo(HaveOccurred())
		cr.r.svc.SetWorkflows(w)
		return w
	}
	pass := func(w *studio.Workflows) {
		Expect(w.Engine().Pass(ctx)).To(Succeed())
		w.Engine().Drain()
	}
	bashCalls := func(cr *callRig) int {
		cr.r.sh.addons.mu.Lock()
		defer cr.r.sh.addons.mu.Unlock()
		n := 0
		for _, c := range cr.r.sh.addons.calls {
			if strings.Contains(c, "|"+bash+"|") {
				n++
			}
		}
		return n
	}
	// startWith starts a run of an agent step that calls bash. ask turns
	// the approval of the step on.
	startScript := func(off, ask bool, script func(workspace.Actor, string) []studiotest.ToolStep) (*callRig, *studio.Workflows, workflows.Run) {
		cr := &callRig{r: newTrigRig(script), off: off}
		var err error
		cr.st, err = wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w := host(cr)
		DeferCleanup(func() { w.Close() })
		ag, err := cr.r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Cleaner", Model: "m", Addons: []string{"sandbox"}, Builtins: []string{"act.addons"}})
		Expect(err).NotTo(HaveOccurred())
		var stepAsk *workflows.Ask
		if ask {
			stepAsk = &workflows.Ask{CanEdit: true, Message: "Check the command"}
		}
		wf, ps, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Clean up", KeepDetails: 24 * time.Hour,
			Acts: []string{"act.addons:sandbox"},
			Steps: []workflows.Step{
				{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg(map[string]any{"agent": ag.ID}),
					Ask: stepAsk},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Cleaned", "message": "{answer}"})},
			},
			Links: []workflows.Link{{From: "a", Field: "answer", To: "n", Input: "answer"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		want := "asks"
		switch {
		case !ask:
			want = "none"
		case off:
			want = "skipped"
		}
		Expect(w.StepApprovals(ctx, wf)["a"].State).To(Equal(want))
		Expect(w.StepApprovals(ctx, wf)["a"].Risky).To(BeTrue(), "its sandbox calls declare no effects")
		run, err := w.RunWorkflow(ctx, alice, wf.ID, nil)
		Expect(err).NotTo(HaveOccurred())
		return cr, w, run
	}
	startWith := func(off, ask bool) (*callRig, *studio.Workflows, workflows.Run) { return startScript(off, ask, script) }
	start := func(off bool) (*callRig, *studio.Workflows, workflows.Run) { return startWith(off, true) }
	// delegating: the agent of the step hands the call to a sub-agent.
	delegating := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		switch {
		case strings.Contains(text, "do the cleanup"):
			return []studiotest.ToolStep{{Tool: bash, Args: args}, {Say: "Removed."}}
		case strings.Contains(text, "approved your call"):
			return []studiotest.ToolStep{{Say: "Done."}}
		}
		return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"do the cleanup","wait":true}`}, {Say: "Delegated."}}
	}
	conversations := func(cr *callRig) []string {
		cr.r.sh.addons.mu.Lock()
		defer cr.r.sh.addons.mu.Unlock()
		var out []string
		for _, c := range cr.r.sh.addons.calls {
			if parts := strings.Split(c, "|"); len(parts) > 2 && parts[2] == bash {
				out = append(out, parts[1])
			}
		}
		return out
	}
	waitCall := func(w *studio.Workflows) studio.ApprovalView {
		var list []studio.ApprovalView
		until("the agent's call to wait", func() bool {
			pass(w)
			var err error
			list, err = w.PendingApprovals(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			return len(list) == 1
		})
		return list[0]
	}
	runOf := func(w *studio.Workflows, id string) workflows.Run {
		r, _, err := w.WorkflowRun(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		return r
	}

	It("holds the call, keeps the step waiting across a restart, and makes the edited call once approved", func() {
		cr, w, run := start(false)
		a := waitCall(w)
		Expect(a.Kind).To(Equal(workflows.ApprovalAgentCall))
		Expect(a.Tool).To(Equal(bash))
		Expect(string(a.Inputs)).To(ContainSubstring("rm old.txt"))
		Expect(a.CanEdit).To(BeTrue())
		Expect(bashCalls(cr)).To(BeZero(), "the call waits")

		By("a restart of the host")
		// The end of the agent's turn makes the engine look at the step
		// again, and a stop during that look interrupts the step. Stop
		// between two looks: a waiting run has none in flight.
		until("the run to wait", func() bool { pass(w); return runOf(w, run.ID).Status == workflows.StatusWaiting })
		w.Close()
		w = host(cr)
		DeferCleanup(func() { w.Close() })
		pass(w)
		Expect(runOf(w, run.ID).Status.Finished()).To(BeFalse(), "the step still waits for the answer")

		_, err := w.AnswerApproval(ctx, alice, a.ID, true, json.RawMessage(`{"command":"rm old.txt.bak"}`))
		Expect(err).NotTo(HaveOccurred())
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(runOf(w, run.ID).Status).To(Equal(workflows.StatusDone))
		Expect(bashCalls(cr)).To(Equal(1), "the approved call ran once")
		cr.r.sh.addons.mu.Lock()
		Expect(strings.Join(cr.r.sh.addons.calls, "\n")).To(ContainSubstring("rm old.txt.bak"), "with the edited arguments")
		cr.r.sh.addons.mu.Unlock()
	})

	It("tells apart calls that differ only in a large number", func() {
		Expect(studio.CallHashForTest("t", json.RawMessage(`{"id":9007199254740993}`))).
			NotTo(Equal(studio.CallHashForTest("t", json.RawMessage(`{"id":9007199254740992}`))))
		Expect(studio.CallHashForTest("t", json.RawMessage(`{"a":1,"b":2}`))).
			To(Equal(studio.CallHashForTest("t", json.RawMessage(`{ "b":2, "a":1 }`))))
	})

	It("tells the agent again when the host stopped before the message was sent", func() {
		cr, w, run := start(false)
		a := waitCall(w)
		until("the turn of the agent to end", func() bool {
			info, err := cr.r.svc.Turn(ctx, alice, chatOfStep(cr.st, run.ID, func() { pass(w) }))
			Expect(err).NotTo(HaveOccurred())
			return !info.Running
		})
		_, err := w.AnswerApproval(ctx, alice, a.ID, true, nil)
		Expect(err).NotTo(HaveOccurred())
		moved, err := cr.st.AdvanceApproval(ctx, a.ID, "", "resumed")
		Expect(err).NotTo(HaveOccurred())
		Expect(moved).To(BeTrue())
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(bashCalls(cr)).To(Equal(1), "the approved call ran")
	})

	It("keeps the approval to be told when the message cannot be sent", func() {
		cr, w, run := start(false)
		a := waitCall(w)
		chat := chatOfStep(cr.st, run.ID, func() { pass(w) })
		until("the turn of the agent to end", func() bool {
			info, err := cr.r.svc.Turn(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			return !info.Running
		})
		// Stop the host before the answer: an answer wakes the engine, and a
		// look it makes before the stop would tell the agent and move the stage.
		w.Close()
		_, err := w.AnswerApproval(ctx, alice, a.ID, true, nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.AgentStateForTest(ctx, alice, chat)
		Expect(err).To(HaveOccurred())
		got, err := cr.st.GetApproval(ctx, a.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Stage).To(BeEmpty())
	})

	It("ends the step without its outputs when the call is rejected", func() {
		cr, w, run := start(false)
		a := waitCall(w)
		_, err := w.AnswerApproval(ctx, alice, a.ID, false, nil)
		Expect(err).NotTo(HaveOccurred())
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(bashCalls(cr)).To(BeZero())
		recs := stepRecords(w, run.ID)
		Expect(recs["n"].Status).To(Equal(workflows.StatusSkipped), "the next step gets nothing")
	})

	It("gives what the chat of the step changes the chain of its run, one hop further", func() {
		cr, w, run := start(false)
		waitCall(w)
		chat := chatOfStep(cr.st, run.ID, func() { pass(w) })
		Expect(cr.r.host.ChainOfChat(ctx, alice, chat)).To(Equal(contract.EventChain{Trace: run.ID, Hops: 1}),
			"a change made by the agent of a step counts toward the longest chain, as one made by an add-on step does")
	})

	It("holds the call of a sub-agent of the step as its own, when the step asks", func() {
		cr, w, _ := startScript(false, true, delegating)
		v := waitCall(w)
		Expect(v.Tool).To(Equal(bash), "the sub-agent's call waits for the approval of the step")
		Expect(bashCalls(cr)).To(BeZero())
	})

	It("runs the call of a sub-agent of the step as the step's chat: its actor and its chain", func() {
		cr, w, run := startScript(false, false, delegating)
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		convs := conversations(cr)
		Expect(convs).NotTo(BeEmpty(), "the sub-agent made the call")
		for _, conv := range convs {
			Expect(cr.r.host.ChainOfChat(ctx, alice, conv)).To(Equal(contract.EventChain{Trace: run.ID, Hops: 1}),
				"the add-on gets the chat of the step, so its change stands in the chain of the run")
			Expect(cr.r.host.ActorOf(ctx, alice, conv, "").Kind).To(Equal(triggers.ActorAgent), "not the owner")
		}
	})

	It("ends the step when nobody answers in time", func() {
		cr, w, run := start(false)
		waitCall(w)
		cr.r.sh.clock.Advance(25 * time.Hour)
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(bashCalls(cr)).To(BeZero())
		list, err := w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})

	It("runs the call unattended when the approval of the step is off, and asks nobody", func() {
		cr, w, run := startWith(false, false)
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(runOf(w, run.ID).Status).To(Equal(workflows.StatusDone))
		Expect(bashCalls(cr)).To(BeNumerically(">=", 1), "the call that may delete ran without a person")
		evs, err := cr.st.Events(ctx, run.ID, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range evs {
			Expect(e.Type).NotTo(BeElementOf("approval_asked", "approval_skipped"))
		}
		list, err := w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})

	It("lets the call run at once when an administrator turned the approvals off, and says so", func() {
		cr, w, run := start(true)
		until("the run to end", func() bool { pass(w); return runOf(w, run.ID).Status.Finished() })
		Expect(bashCalls(cr)).To(BeNumerically(">=", 1))
		_, recs, err := w.WorkflowRun(ctx, alice, run.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(recs).NotTo(BeEmpty())
		evs, err := cr.st.Events(ctx, run.ID, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		skipped := 0
		for _, e := range evs {
			if e.Type == "approval_skipped" {
				skipped++
			}
		}
		Expect(skipped).To(BeNumerically(">=", 2), "the step and its call say they ran without asking")
		list, err := w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})
})

// chatOfStep is the chat that the waiting agent step works in. The call of
// the agent can wait for its answer before the step records its chat, so
// it makes a pass and looks again until the step has.
func chatOfStep(st wfstore.Store, runID string, pass func()) string {
	var chat string
	Eventually(func() string {
		pass()
		recs, err := st.StepRuns(context.Background(), runID)
		Expect(err).NotTo(HaveOccurred())
		for _, rec := range recs {
			var wait struct {
				Data struct {
					Chat string `json:"chat"`
				} `json:"data"`
			}
			if json.Unmarshal(rec.Wait, &wait) == nil && wait.Data.Chat != "" {
				chat = wait.Data.Chat
				return chat
			}
		}
		return ""
	}, 10*time.Second, 10*time.Millisecond).ShouldNot(BeEmpty(), "a step waits for a chat")
	return chat
}
