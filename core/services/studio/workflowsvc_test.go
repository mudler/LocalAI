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
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// giveSummary is the model of an agent step: it gives its result with
// give_result when the tool is there, and says a line.
var giveSummary = func(workspace.Actor, string) []studiotest.ToolStep {
	return []studiotest.ToolStep{{Tool: studio.GiveResultName, Args: `{"summary":"all fine"}`}, {Say: "Done."}}
}

var _ = Describe("the workflows host", func() {
	ctx := context.Background()

	rig := func(script func(workspace.Actor, string) []studiotest.ToolStep) (*trigRig, *studio.Workflows) {
		r := newTrigRig(script)
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
		return r, w
	}
	cfg := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		Expect(err).NotTo(HaveOccurred())
		return raw
	}
	// finish advances the runs until the run ends.
	finish := func(w *studio.Workflows, runID string) workflows.Run {
		var r workflows.Run
		until("the workflow run to end", func() bool {
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			var err error
			r, _, err = w.WorkflowRun(ctx, alice, runID)
			Expect(err).NotTo(HaveOccurred())
			return r.Status.Finished()
		})
		return r
	}

	It("runs an agent step that gives its declared outputs, and the next step reads them", func() {
		r, w := rig(giveSummary)
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Summarizer", Model: "m",
			Outputs: []fields.Field{{Path: "summary", Type: fields.Text}}})
		Expect(err).NotTo(HaveOccurred())
		wf, ps, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Summary", KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg(map[string]any{"agent": ag.ID, "instructions": "Sum it up."})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Summary", "message": "{summary}"})},
			},
			Links: []workflows.Link{{From: "start", To: "a"}, {From: "a", Field: "summary", To: "n", Input: "summary"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		run, err := w.RunWorkflow(ctx, alice, wf.ID, map[string]any{})
		Expect(err).NotTo(HaveOccurred())
		Expect(run.ID).To(HavePrefix(studio.WorkflowRunPrefix))
		got := finish(w, run.ID)
		Expect(got.Status).To(Equal(workflows.StatusDone), got.Error)
		found := false
		for _, n := range r.notes() {
			if n.Title == "Summary" && n.Body == "all fine" {
				found = true
			}
		}
		Expect(found).To(BeTrue(), "the Inbox row has the given summary")
		gave := r.h.ResultsFor(studio.GiveResultName)
		Expect(gave).To(HaveLen(1))
		Expect(gave[0].Err).NotTo(HaveOccurred())
		rec, err := r.svc.Get(ctx, alice, gave[0].Chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Origin).To(Equal("workflow"))
		Expect(rec.OriginID).To(Equal(run.ID + "/a/0"))
		pol, ok := r.svc.ActPolicyForTest(ctx, rec)
		Expect(ok).To(BeTrue(), "the chat of an agent step is unattended")
		Expect(pol.Held).NotTo(ContainElement("act.send"), "the step does not let the agent send")
	})

	It("gives an agent that declares no outputs its last answer as answer", func() {
		r, w := rig(saySummary)
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Plain", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Plain", KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{
				{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg(map[string]any{"agent": ag.ID})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Plain", "message": "{answer}"})},
			},
			Links: []workflows.Link{{From: "a", Field: "answer", To: "n", Input: "answer"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		run, err := w.RunWorkflow(ctx, alice, wf.ID, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(finish(w, run.ID).Status).To(Equal(workflows.StatusDone))
		Expect(r.h.ResultsFor(studio.GiveResultName)).To(BeEmpty())
		bodies := []string{}
		for _, n := range r.notes() {
			bodies = append(bodies, n.Body)
		}
		Expect(bodies).To(ContainElement("All caught up."))
	})

	It("starts the workflow of a trigger instead of a chat, and ends the trigger run with it", func() {
		r, w := rig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ = triggers.KindEvent, "", ""
		t.Source, t.EventType = "example-hook", "push"
		Expect(r.sh.trg.PutTrigger(ctx, t)).To(Succeed())
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "On push", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Pushed"})},
			},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(wf.Enabled).To(BeTrue(), "the trigger is on, so the new workflow is too")
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, false)).To(Succeed())

		By("a workflow that is off: the trigger run is skipped")
		Expect(r.host.Publish(ctx, t.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k0", Payload: []byte(`{"ref":"main"}`)})).To(Succeed())
		skipped := r.waitEnded(t.ID)
		Expect(skipped.Status).To(Equal(triggers.StatusSkipped))

		By("a workflow that is on: the event goes to the engine")
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		r.sh.clock.Advance(time.Hour) // past the gap of the trigger
		Expect(r.host.Publish(ctx, t.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k1", Payload: []byte(`{"ref":"main"}`)})).To(Succeed())
		var trun triggers.Run
		until("the trigger run to start the workflow", func() bool {
			r.pass()
			trun = r.lastRun(t.ID)
			return strings.HasPrefix(trun.ChatID, studio.WorkflowRunPrefix)
		})
		got := finish(w, trun.ChatID)
		Expect(got.Status).To(Equal(workflows.StatusDone), got.Error)
		Expect(got.TriggerRunID).To(Equal(trun.ID))
		Expect(string(got.Input)).To(MatchJSON(`{"ref":"main"}`))
		ended := r.waitEnded(t.ID)
		Expect(ended.Status).To(Equal(triggers.StatusDone))
		Expect(ended.Payload).To(BeEmpty(), "the workflow run holds the data, under its own retention: the trigger run keeps none")
		titles := []string{}
		for _, n := range r.notes() {
			titles = append(titles, n.Title)
		}
		Expect(titles).To(ContainElement("Pushed"))
	})

	It("records the trigger run of a workflow with a paused agent as skipped", func() {
		r, w := rig(saySummary)
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Plain", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		t := r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ = triggers.KindEvent, "", ""
		t.Source, t.EventType = "example-hook", "push"
		Expect(r.sh.trg.PutTrigger(ctx, t)).To(Succeed())
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "On push", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg(map[string]any{"agent": ag.ID})},
			},
			Links: []workflows.Link{{From: "start", To: "a"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		_, err = r.svc.SetAgentPaused(ctx, alice, ag.ID, true)
		Expect(err).NotTo(HaveOccurred())

		Expect(r.host.Publish(ctx, t.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k1", Payload: []byte(`{}`)})).To(Succeed())
		var trun triggers.Run
		until("the trigger run to start the workflow", func() bool {
			r.pass()
			trun = r.lastRun(t.ID)
			return strings.HasPrefix(trun.ChatID, studio.WorkflowRunPrefix)
		})
		finish(w, trun.ChatID)
		ended := r.waitEnded(t.ID)
		Expect(ended.Status).To(Equal(triggers.StatusSkipped), ended.Reason)
		Expect(ended.Reason).To(ContainSubstring("paused"))
	})

	It("gives the workflow run the chain of reactions of its event, and skips one past the cap", func() {
		r, w := rig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ = triggers.KindEvent, "", ""
		t.Source, t.EventType = "example-hook", "push"
		Expect(r.sh.trg.PutTrigger(ctx, t)).To(Succeed())
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "On push", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Pushed"})},
			},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())

		By("an event of a chain: the run carries it")
		Expect(r.host.Publish(ctx, t.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k1", Payload: []byte(`{}`),
			Trace: "ev-first", Hops: engine.MaxHops})).To(Succeed())
		var trun triggers.Run
		until("the trigger run to start the workflow", func() bool {
			r.pass()
			trun = r.lastRun(t.ID)
			return strings.HasPrefix(trun.ChatID, studio.WorkflowRunPrefix)
		})
		got := finish(w, trun.ChatID)
		Expect(got.Trace).To(Equal("ev-first"))
		Expect(got.Hops).To(Equal(engine.MaxHops))
		r.waitEnded(t.ID)

		By("an event past the cap: the trigger run is skipped")
		r.sh.clock.Advance(time.Hour) // past the gap of the trigger
		Expect(r.host.Publish(ctx, t.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k2", Payload: []byte(`{}`),
			Trace: "ev-first", Hops: engine.MaxHops + 1})).To(Succeed())
		var skipped triggers.Run
		until("the trigger run to be skipped", func() bool {
			r.pass()
			skipped = r.lastRun(t.ID)
			return skipped.DueKey == triggers.EventPrefix+"k2" && skipped.Status.Final()
		})
		Expect(skipped.Status).To(Equal(triggers.StatusSkipped))
		Expect(skipped.Reason).To(ContainSubstring("too many automations"))
	})

	It("lets a step read the fields the owner set on a webhook", func() {
		r, w := rig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ = triggers.KindEvent, "", ""
		t.Source = "webhook"
		t.Fields = []triggers.DataField{
			{Field: fields.Field{Path: "kind", Type: fields.Text}, Required: true},
			{Field: fields.Field{Path: "contact.email", Type: fields.Text}},
		}
		Expect(r.sh.trg.PutTrigger(ctx, t)).To(Succeed())
		_, ps, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Bookings", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Booked: {kind}"})},
				{ID: "p", Kind: "paths", ConfigVersion: 1, Config: cfg(map[string]any{"paths": []map[string]any{
					{"id": "work", "when": []map[string]any{{"path": "contact.email", "op": "contains", "value": "@example.com"}}}}})},
			},
			Links: []workflows.Link{{From: "start", Field: "kind", To: "n", Input: "kind"}, {From: "start", Field: "contact", To: "p", Input: "contact"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty(), "kind is text and contact is a record of the webhook")
	})

	It("makes the workflow of a trigger that is on in one save: turned on, or refused with nothing stored", func() {
		r, w := rig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		Expect(t.Enabled).To(BeTrue())
		bad := workflows.Workflow{Name: "Broken", KeepDetails: 24 * time.Hour, Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": ""})},
			},
			Links: []workflows.Link{{From: "start", To: "n"}}}
		_, ps, err := w.SaveWorkflow(ctx, alice, bad, 0)
		Expect(err).To(MatchError(engine.ErrProblems), "a live trigger must not skip its events behind a workflow that is off")
		Expect(ps).NotTo(BeEmpty())
		list, err := w.ListWorkflows(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty(), "nothing is stored, so the trigger keeps starting its chat")

		good := bad
		good.Steps = []workflows.Step{bad.Steps[0], {ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "Done"})}}
		wf, ps, err := w.SaveWorkflow(ctx, alice, good, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		Expect(wf.Enabled).To(BeTrue(), "the workflow takes over the trigger turned on")
	})

	It("refuses a trigger that already starts another workflow", func() {
		r, w := rig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		one := workflows.Workflow{Name: "One", Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})}}}
		_, _, err := w.SaveWorkflow(ctx, alice, one, 0)
		Expect(err).NotTo(HaveOccurred())
		one.Name = "Two"
		_, _, err = w.SaveWorkflow(ctx, alice, one, 0)
		Expect(err).To(MatchError(studio.ErrBadWorkflow))
		_, _, err = w.SaveWorkflow(ctx, bob, one, 0)
		Expect(err).To(MatchError(studio.ErrBadWorkflow), "another person's trigger")
	})

	It("keeps the workflows and runs of one person from another", func() {
		_, w := rig(saySummary)
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Mine",
			Steps: []workflows.Step{{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "x"})}}}, 0)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = w.GetWorkflow(ctx, bob, wf.ID)
		Expect(err).To(MatchError(studio.ErrWorkflowNotFound))
		_, err = w.RunWorkflow(ctx, bob, wf.ID, nil)
		Expect(err).To(MatchError(studio.ErrWorkflowNotFound))
		run, err := w.RunWorkflow(ctx, alice, wf.ID, nil)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = w.WorkflowRun(ctx, bob, run.ID)
		Expect(err).To(MatchError(studio.ErrWorkflowNotFound))
		Expect(w.StopWorkflowRun(ctx, bob, run.ID)).To(MatchError(studio.ErrWorkflowNotFound))
		Expect(w.DeleteWorkflow(ctx, bob, wf.ID)).To(MatchError(studio.ErrWorkflowNotFound))
	})
})
