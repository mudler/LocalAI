package studio_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the approvals of the workflows", func() {
	ctx := context.Background()
	const (
		bob   = "bob"   // writes to alice's project
		carol = "carol" // reads alice's project
		dave  = "dave"  // has no access
	)

	type approvalRig struct {
		r    *trigRig
		w    *studio.Workflows
		proj *projects.Service
		off  *atomic.Bool
	}
	newRig := func() approvalRig {
		sh := newShared()
		ps, err := projects.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		proj := projects.NewService(projects.Options{Store: ps, Files: sh.files, OwnerName: func(_ context.Context, p string) string {
			if p == alice {
				return "Alice Rossi"
			}
			return p
		}})
		sh.deps = func(d *studio.Deps) { d.Projects = proj }
		r := sh.rig(saySummary, studio.TriggerOptions{})
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		off := &atomic.Bool{}
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour, Clock: sh.clock, ApprovalsOff: off.Load})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
		return approvalRig{r: r, w: w, proj: proj, off: off}
	}
	cfg := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		Expect(err).NotTo(HaveOccurred())
		return raw
	}
	admin := workspace.Actor{Principal: files.AdminPrincipal}
	share := func(ar approvalRig, who string, p projects.Project, m workspace.Mode) {
		abs, err := ar.r.sh.files.Abs(alice, "Projects/"+p.Slug)
		Expect(err).NotTo(HaveOccurred())
		Expect(ar.r.sh.files.Store().Grant(ctx, admin, who, abs, m)).To(Succeed())
	}
	pass := func(w *studio.Workflows) {
		Expect(w.Engine().Pass(ctx)).To(Succeed())
		w.Engine().Drain()
	}
	run := func(w *studio.Workflows, id string) workflows.Run {
		r, _, err := w.WorkflowRun(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		return r
	}
	// asked advances the runs until alice has a request.
	asked := func(w *studio.Workflows) {
		until("the run to ask", func() bool {
			pass(w)
			list, err := w.PendingApprovals(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			return len(list) > 0
		})
	}
	approvalRows := func(r *trigRig) []notify.Notification {
		var out []notify.Notification
		for _, n := range r.notes() {
			if n.Kind == notify.KindNeedsAttention && n.Link == "/app/automations" {
				out = append(out, n)
			}
		}
		return out
	}
	// asking saves a workflow of alice whose Inbox step asks first.
	asking := func(ar approvalRig, ask workflows.Ask, project string) workflows.Workflow {
		wf, ps, err := ar.w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Weekly note", KeepDetails: 24 * time.Hour, ProjectID: project,
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", Title: "Post the note", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Note", "message": "{text}"}), Ask: &ask},
			},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		return wf
	}

	It("asks the owner and the people who write to the project; the first answer counts", func() {
		ar := newRig()
		p, err := ar.proj.Create(ctx, alice, projects.CreateInput{Name: "Garden"})
		Expect(err).NotTo(HaveOccurred())
		share(ar, bob, p, workspace.ModeWrite)
		share(ar, carol, p, workspace.ModeRead)
		wf := asking(ar, workflows.Ask{Who: []string{engine.WhoOwner, engine.WhoProject}, CanEdit: true, Message: "Check the text"}, p.ID)

		started, err := ar.w.RunWorkflow(ctx, alice, wf.ID, map[string]any{"text": "first draft"})
		Expect(err).NotTo(HaveOccurred())
		asked(ar.w)
		Expect(run(ar.w, started.ID).Status.Finished()).To(BeFalse())

		mine, err := ar.w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(mine).To(HaveLen(1))
		a := mine[0]
		Expect(a.CanAnswer).To(BeTrue())
		Expect(a.Message).To(Equal("Check the text"))
		Expect(a.StepTitle).To(Equal("Post the note"))
		Expect(a.WorkflowName).To(Equal("Weekly note"))
		Expect(a.Inputs).NotTo(BeEmpty(), "the run keeps its details, so the inputs are shown")
		rows := approvalRows(ar.r)
		Expect(rows).To(HaveLen(1), "the request is a row of the owner's Inbox")
		Expect(rows[0].Title).To(Equal("Weekly note waits for you"))
		Expect(rows[0].Code).To(Equal("approval.message"), "the interface words the row in the language of the person")
		Expect(rows[0].Params).To(Equal(map[string]any{"workflow": "Weekly note", "step": "Post the note", "message": "Check the text"}))

		forBob, err := ar.w.PendingApprovals(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(forBob).To(HaveLen(1))
		Expect(forBob[0].CanAnswer).To(BeTrue())
		Expect(forBob[0].OwnerName).To(Equal("Alice Rossi"))

		forCarol, err := ar.w.PendingApprovals(ctx, carol)
		Expect(err).NotTo(HaveOccurred())
		Expect(forCarol).To(HaveLen(1))
		Expect(forCarol[0].CanAnswer).To(BeFalse(), "read access sees and cannot answer")
		_, err = ar.w.AnswerApproval(ctx, carol, a.ID, true, nil)
		Expect(err).To(MatchError(studio.ErrApprovalReadOnly))

		forDave, err := ar.w.PendingApprovals(ctx, dave)
		Expect(err).NotTo(HaveOccurred())
		Expect(forDave).To(BeEmpty())
		_, err = ar.w.AnswerApproval(ctx, dave, a.ID, true, nil)
		Expect(err).To(MatchError(studio.ErrApprovalNotFound))

		_, err = ar.w.AnswerApproval(ctx, bob, a.ID, false, json.RawMessage(`{"text":"x"}`))
		Expect(err).To(MatchError(studio.ErrBadApproval), "a rejection takes no edits")
		got, err := ar.w.AnswerApproval(ctx, bob, a.ID, true, json.RawMessage(`{"text":"edited by bob"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Answer).To(Equal(workflows.AnswerApproved))
		_, err = ar.w.AnswerApproval(ctx, alice, a.ID, false, nil)
		Expect(err).To(MatchError(studio.ErrApprovalAnswered), "the first answer counts")

		Expect(approvalRows(ar.r)).To(BeEmpty(), "an answered request leaves the Inbox")
		until("the run to end", func() bool { pass(ar.w); return run(ar.w, started.ID).Status.Finished() })
		Expect(run(ar.w, started.ID).Status).To(Equal(workflows.StatusDone))
		posted := false
		for _, n := range ar.r.notes() {
			if n.Title == "Note" && n.Body == "edited by bob" {
				posted = true
			}
		}
		Expect(posted).To(BeTrue(), "the step ran with the edited inputs")
	})

	It("checks the access to the project when someone answers", func() {
		ar := newRig()
		p, err := ar.proj.Create(ctx, alice, projects.CreateInput{Name: "Garden"})
		Expect(err).NotTo(HaveOccurred())
		share(ar, bob, p, workspace.ModeWrite)
		wf := asking(ar, workflows.Ask{Who: []string{engine.WhoProject}}, p.ID)
		started, err := ar.w.RunWorkflow(ctx, alice, wf.ID, map[string]any{"text": "a"})
		Expect(err).NotTo(HaveOccurred())
		asked(ar.w)
		list, err := ar.w.PendingApprovals(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))

		abs, err := ar.r.sh.files.Abs(alice, "Projects/"+p.Slug)
		Expect(err).NotTo(HaveOccurred())
		Expect(ar.r.sh.files.Store().Revoke(ctx, admin, bob, abs)).To(Succeed())
		_, err = ar.w.AnswerApproval(ctx, bob, list[0].ID, true, nil)
		Expect(err).To(MatchError(studio.ErrApprovalNotFound), "a revoke holds at once")
		_, err = ar.w.AnswerApproval(ctx, alice, list[0].ID, false, nil)
		Expect(err).NotTo(HaveOccurred(), "the owner may always answer")
		until("the run to end", func() bool { pass(ar.w); return run(ar.w, started.ID).Status.Finished() })
		recs := stepRecords(ar.w, started.ID)
		Expect(recs["n"].Status).To(Equal(workflows.StatusSkipped), "a rejected step is skipped")
	})

	It("asks only the owner of a step that does not ask the project", func() {
		ar := newRig()
		p, err := ar.proj.Create(ctx, alice, projects.CreateInput{Name: "Garden"})
		Expect(err).NotTo(HaveOccurred())
		share(ar, bob, p, workspace.ModeWrite)
		wf := asking(ar, workflows.Ask{}, p.ID)
		_, err = ar.w.RunWorkflow(ctx, alice, wf.ID, map[string]any{"text": "a"})
		Expect(err).NotTo(HaveOccurred())
		asked(ar.w)
		list, err := ar.w.PendingApprovals(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})

	It("refuses a project that is not the owner's and asking a project without one", func() {
		ar := newRig()
		_, _, err := ar.w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "x", KeepDetails: 24 * time.Hour, ProjectID: "nope",
			Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})}}}, 0)
		Expect(err).To(MatchError(studio.ErrBadWorkflow))
		_, ps, err := ar.w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "y", KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "t", "message": "m"}), Ask: &workflows.Ask{Who: []string{engine.WhoProject}}},
			},
			Links: []workflows.Link{{From: "start", To: "n"}}}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(ContainElement(HaveField("Code", "ask.no_project")))
	})

	It("closes a request that nobody answers in time", func() {
		ar := newRig()
		wf := asking(ar, workflows.Ask{Wait: time.Hour, IfNoAnswer: workflows.IfNoAnswerStop}, "")
		started, err := ar.w.RunWorkflow(ctx, alice, wf.ID, map[string]any{"text": "a"})
		Expect(err).NotTo(HaveOccurred())
		asked(ar.w)
		Expect(approvalRows(ar.r)).To(HaveLen(1))
		ar.r.sh.clock.Advance(2 * time.Hour)
		until("the run to end", func() bool { pass(ar.w); return run(ar.w, started.ID).Status.Finished() })
		Expect(run(ar.w, started.ID).Status).To(Equal(workflows.StatusStopped))
		Expect(approvalRows(ar.r)).To(BeEmpty())
		list, err := ar.w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})

	It("closes the request of a run that is stopped", func() {
		ar := newRig()
		wf := asking(ar, workflows.Ask{}, "")
		started, err := ar.w.RunWorkflow(ctx, alice, wf.ID, map[string]any{"text": "a"})
		Expect(err).NotTo(HaveOccurred())
		asked(ar.w)
		Expect(ar.w.StopWorkflowRun(ctx, alice, started.ID)).To(Succeed())
		Expect(approvalRows(ar.r)).To(BeEmpty())
		list, err := ar.w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
	})

	It("says which opted-in steps the server switch lets run without asking", func() {
		ar := newRig()
		ag, err := ar.r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Writer", Model: "m", Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
		wf := workflows.Workflow{Name: "Edit", Owner: alice, Acts: []string{"act.addons:office"}, KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg(map[string]any{"agent": ag.ID})},
			},
			Links: []workflows.Link{{From: "start", To: "a"}}}
		Expect(ar.w.StepApprovals(ctx, wf)["a"]).To(Equal(engine.StepApproval{State: engine.ApprovalNone, Risky: true}), "approvals are opt-in")
		Expect(ar.w.StepApprovals(ctx, wf)["start"].State).To(Equal(engine.ApprovalNone))
		wf.Steps[1].Ask = &workflows.Ask{}
		Expect(ar.w.StepApprovals(ctx, wf)["a"].State).To(Equal(engine.ApprovalAsks))
		ar.off.Store(true)
		Expect(ar.w.ApprovalsOff()).To(BeTrue())
		Expect(ar.w.StepApprovals(ctx, wf)["a"].State).To(Equal(engine.ApprovalSkipped))
		wf.Steps[1].Ask = nil
		Expect(ar.w.StepApprovals(ctx, wf)["a"].State).To(Equal(engine.ApprovalNone), "the switch says nothing of a step that did not ask")
	})
})

// stepRecords reads the record of each step of a run of alice.
func stepRecords(w *studio.Workflows, runID string) map[string]workflows.StepRun {
	_, recs, err := w.WorkflowRun(context.Background(), alice, runID)
	Expect(err).NotTo(HaveOccurred())
	out := map[string]workflows.StepRun{}
	for _, sr := range recs {
		if sr.Item == workflows.StepRecord {
			out[sr.StepID] = sr
		}
	}
	return out
}
