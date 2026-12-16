package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/privacy"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	chatstore "github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// reviewRig is a chats service with a triggers host and a workflows host.
func reviewRig(topts studio.TriggerOptions, wopts studio.WorkflowOptions, script func(workspace.Actor, string) []studiotest.ToolStep) (*trigRig, *studio.Workflows) {
	r := newShared().rig(script, topts)
	if wopts.Store == nil {
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		wopts.Store = st
	}
	wopts.Tick = time.Hour
	w, err := studio.NewWorkflows(r.svc, wopts)
	Expect(err).NotTo(HaveOccurred())
	r.svc.SetWorkflows(w)
	DeferCleanup(w.Close)
	return r, w
}

func stepConfig(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	Expect(err).NotTo(HaveOccurred())
	return raw
}

func oneStep(kind string, c map[string]any) []workflows.Step {
	return []workflows.Step{{ID: "n", Kind: kind, ConfigVersion: 1, Config: stepConfig(c)}}
}

var _ = Describe("the add-on tools of a workflow", func() {
	ctx := context.Background()

	It("has no tool of an add-on the owner may not use", func() {
		allowed := false
		_, w := reviewRig(studio.TriggerOptions{
			Catalog: func(context.Context) ([]studio.CatalogSource, error) {
				return []studio.CatalogSource{{ID: "notes", Tools: []contract.ToolDefinition{{Name: "search", Kind: contract.ToolKindRead}}}}, nil
			},
			AddonAccess: func(context.Context, string) (map[string]bool, error) { return map[string]bool{"notes": allowed}, nil },
		}, studio.WorkflowOptions{}, saySummary)
		wf := workflows.Workflow{Name: "Search", Steps: oneStep("addon", map[string]any{"addon": "notes", "tool": "search"})}
		_, ps, err := w.SaveWorkflow(ctx, alice, wf, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(ContainElement(HaveField("Code", "addon.unknown_tool")))
		allowed = true
		_, ps, err = w.SaveWorkflow(ctx, alice, wf, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
	})
})

var _ = Describe("the Inbox step of a workflow", func() {
	It("writes one row for one key, however often it is tried", func() {
		r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
		n := node.Note{Owner: alice, Key: "wf:r:n:0", Title: "Once", Body: "b"}
		Expect(w.PostInboxForTest(context.Background(), n)).To(Succeed())
		Expect(w.PostInboxForTest(context.Background(), n)).To(Succeed())
		Expect(r.notes()).To(HaveLen(1))
	})
})

// brokenApprovals fails the reads of the approvals while broken is set.
type brokenApprovals struct {
	wfstore.Store
	approval, version *atomic.Bool
}

var errBroken = errors.New("the store is down")

func (s brokenApprovals) GetApproval(ctx context.Context, id string) (workflows.Approval, error) {
	if s.approval.Load() {
		return workflows.Approval{}, errBroken
	}
	return s.Store.GetApproval(ctx, id)
}

func (s brokenApprovals) WorkflowVersion(ctx context.Context, id string, version int) (workflows.Workflow, error) {
	if s.version.Load() {
		return workflows.Workflow{}, errBroken
	}
	return s.Store.WorkflowVersion(ctx, id, version)
}

type brokenChats struct {
	chatstore.Store
	broken *atomic.Bool
}

func (s brokenChats) GetChat(ctx context.Context, principal, id string) (session.ChatRecord, error) {
	if s.broken.Load() {
		return session.ChatRecord{}, errBroken
	}
	return s.Store.GetChat(ctx, principal, id)
}

var _ = Describe("the approvals of a workflow", func() {
	ctx := context.Background()

	// waiting starts a run that waits for an approval of its Inbox step.
	waiting := func(start context.Context, st wfstore.Store) (*studio.Workflows, string) {
		_, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{Store: st}, saySummary)
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Note", KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: stepConfig(map[string]any{})},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: stepConfig(map[string]any{"title": "t"}), Ask: &workflows.Ask{CanEdit: true}},
			},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.RunWorkflow(start, alice, wf.ID, nil)
		Expect(err).NotTo(HaveOccurred())
		var id string
		until("the run to ask", func() bool {
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			list, err := w.PendingApprovals(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			if len(list) == 1 {
				id = list[0].ID
			}
			return id != ""
		})
		return w, id
	}

	It("offers no edits for a run that keeps no content, and refuses them", func() {
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, id := waiting(privacy.WithLevel(ctx, privacy.ZeroRetention), st)
		list, err := w.PendingApprovals(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list[0].CanEdit).To(BeFalse())
		_, err = w.AnswerApproval(ctx, alice, id, true, json.RawMessage(`{"title":"x"}`))
		Expect(err).To(MatchError(studio.ErrBadApproval))
	})

	It("reports a failed read, and does not say that the request is not there", func() {
		inner, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		st := brokenApprovals{Store: inner, approval: &atomic.Bool{}, version: &atomic.Bool{}}
		w, id := waiting(ctx, st)
		st.version.Store(true)
		_, err = w.PendingApprovals(ctx, alice)
		Expect(err).To(MatchError(errBroken))
		st.version.Store(false)
		st.approval.Store(true)
		_, err = w.AnswerApproval(ctx, alice, id, true, nil)
		Expect(err).To(MatchError(errBroken))
	})

	It("reports a failed read of the chat of an agent step", func() {
		sh := newShared()
		broken := &atomic.Bool{}
		sh.deps = func(d *studio.Deps) { d.Store = brokenChats{Store: d.Store, broken: broken} }
		r := sh.rig(saySummary, studio.TriggerOptions{})
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(w.Close)
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Title: "c", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		broken.Store(true)
		_, err = w.AgentStateForTest(ctx, alice, rec.ID)
		Expect(err).To(MatchError(errBroken))
	})
})

// boundWorkflow saves a workflow that an event trigger starts.
func boundWorkflow(r *trigRig, w *studio.Workflows, in studio.TriggerInput) (triggers.Trigger, workflows.Workflow) {
	tr := r.schedule(in)
	tr.Kind, tr.Schedule, tr.TZ = triggers.KindEvent, "", ""
	tr.Source, tr.EventType = "example-hook", "push"
	Expect(r.sh.trg.PutTrigger(context.Background(), tr)).To(Succeed())
	wf, _, err := w.SaveWorkflow(context.Background(), alice, workflows.Workflow{Name: "On push", KeepDetails: 24 * time.Hour,
		Start: workflows.Start{TriggerID: tr.ID},
		Steps: []workflows.Step{
			{ID: "start", Kind: "start", ConfigVersion: 1, Config: stepConfig(map[string]any{})},
			{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: stepConfig(map[string]any{"title": "Pushed"})},
		},
		Links: []workflows.Link{{From: "start", To: "n"}},
	}, 0)
	Expect(err).NotTo(HaveOccurred())
	return tr, wf
}

var _ = Describe("deleting an automation", func() {
	ctx := context.Background()

	DescribeTable("takes the workflow of the deleted trigger with it",
		func(del func(*trigRig, string) error) {
			r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
			tr, wf := boundWorkflow(r, w, studio.TriggerInput{})
			Expect(del(r, tr.ID)).To(Succeed())
			_, _, err := w.GetWorkflow(ctx, alice, wf.ID)
			Expect(err).To(MatchError(studio.ErrWorkflowNotFound))
		},
		Entry("by its owner", func(r *trigRig, id string) error { return r.host.DeleteTrigger(ctx, alice, id) }),
		Entry("by an admin", func(r *trigRig, id string) error { return r.host.AdminDeleteTrigger(ctx, id) }),
	)

	It("takes the trigger with a workflow that an admin deletes", func() {
		r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
		tr, wf := boundWorkflow(r, w, studio.TriggerInput{})
		Expect(w.AdminDeleteWorkflow(ctx, wf.ID)).To(Succeed())
		_, err := r.host.GetTrigger(ctx, alice, tr.ID)
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("a trigger that starts a workflow", func() {
	ctx := context.Background()

	finish := func(r *trigRig, w *studio.Workflows, triggerID string) {
		until("the workflow run to end", func() bool {
			r.pass()
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			runs, err := r.sh.trg.ListRuns(ctx, triggerID, 1)
			Expect(err).NotTo(HaveOccurred())
			return len(runs) == 1 && runs[0].Status.Final()
		})
	}

	It("does not run a connector trigger while its capability is off", func() {
		r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
		r.svc.SetCapabilityGate(&capSwitch{})
		tr, wf := boundWorkflow(r, w, studio.TriggerInput{})
		tr.Route.Binding = "b1"
		Expect(r.sh.trg.PutTrigger(ctx, tr)).To(Succeed())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		Expect(r.host.Publish(ctx, tr.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k1", Payload: []byte(`{}`)})).To(Succeed())
		finish(r, w, tr.ID)
		runs, err := w.WorkflowRuns(ctx, alice, wf.ID, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(runs).To(BeEmpty())
		Expect(r.lastRun(tr.ID).Status).To(Equal(triggers.StatusSkipped))
	})

	It("removes a spent one-off connector trigger when its workflow run ends", func() {
		r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
		gate := &capSwitch{}
		gate.set(studio.CapTriggersRun, true)
		r.svc.SetCapabilityGate(gate)
		tr, wf := boundWorkflow(r, w, studio.TriggerInput{})
		tr.Kind, tr.Schedule, tr.TZ, tr.Source, tr.EventType = triggers.KindSchedule, "once 2026-10-27 08:00", "UTC", "", ""
		tr.Route.Binding = "b1"
		Expect(r.sh.trg.PutTrigger(ctx, tr)).To(Succeed())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		r.sh.clock.Advance(61 * time.Minute)
		until("the one-off trigger to be removed", func() bool {
			r.pass()
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			_, err := r.sh.trg.GetTrigger(ctx, tr.ID)
			return errors.Is(err, triggers.ErrNotFound)
		})
	})
})

var _ = Describe("closing the workflows host", func() {
	It("does not pass a turn that is being counted", func() {
		_, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
		release := w.HoldRegistrationForTest()
		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			w.Close()
			close(closed)
		}()
		Consistently(closed, "100ms").ShouldNot(BeClosed())
		release()
		Eventually(closed).Should(BeClosed())
	})
})

var _ = Describe("the input of a workflow that a webhook starts", func() {
	ctx := context.Background()

	DescribeTable("has the fields of the whole body",
		func(contentType, body string, size int) {
			r, w := reviewRig(studio.TriggerOptions{}, studio.WorkflowOptions{}, saySummary)
			tr, wf := boundWorkflow(r, w, studio.TriggerInput{})
			Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
			Expect(r.host.Publish(ctx, tr.ID, triggers.Event{Source: "example-hook", Type: "push", DedupeKey: "k1",
				ContentType: contentType, Payload: []byte(body)})).To(Succeed())
			var runs []workflows.Run
			until("the workflow run to start", func() bool {
				r.pass()
				var err error
				runs, err = w.WorkflowRuns(ctx, alice, wf.ID, 1)
				Expect(err).NotTo(HaveOccurred())
				return len(runs) == 1
			})
			var in struct {
				Pad  string `json:"pad"`
				Last string `json:"last"`
			}
			Expect(json.Unmarshal(runs[0].Input, &in)).To(Succeed())
			Expect(in.Last).To(Equal("end"))
			Expect(in.Pad).To(HaveLen(size))
		},
		Entry("a large JSON body", "application/json", `{"pad":"`+strings.Repeat("a", 20000)+`","last":"end"}`, 20000),
		Entry("a form", "application/x-www-form-urlencoded", "pad=abc&last=end", 3),
	)
})
