package engine_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func withAsk(a workflows.Ask) func(*workflows.Step) {
	return func(s *workflows.Step) { s.Ask = &a }
}

func withEach(e workflows.Each) func(*workflows.Step) {
	return func(s *workflows.Step) { s.Each = &e }
}

func withRetry(n int, backoff time.Duration) func(*workflows.Step) {
	return func(s *workflows.Step) { s.Retry = workflows.Retry{Attempts: n, Backoff: backoff} }
}

func approvalFor(r *rig, runID, step string) workflows.Approval {
	evs := r.events(runID, engine.EventApprovalAsked)
	for _, ev := range evs {
		if ev.StepID == step {
			var d engine.EventData
			Expect(json.Unmarshal(ev.Data, &d)).To(Succeed())
			a, err := r.s.GetApproval(context.Background(), d.Approval)
			Expect(err).NotTo(HaveOccurred())
			return a
		}
	}
	Fail("no approval of " + step)
	return workflows.Approval{}
}

var _ = Describe("Running a workflow", func() {
	ctx := context.Background()

	Describe("order and data", func() {
		It("runs the steps in order and carries the data along the lines", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{
				fake("a", fakeConfig{Out: []fields.Field{text("summary")}, Give: map[string]any{"summary": "hello"}}),
				fake("b", fakeConfig{In: []fields.Field{text("text")}, Out: []fields.Field{text("again")}, Echo: map[string]string{"again": "text"}}),
				fake("c", fakeConfig{}),
			}, link("a", "summary", "b", "text"), then("b", "c")))
			run := r.start(ctx, w, map[string]any{"subject": "hi"})
			Expect(run.Status).To(Equal(workflows.StatusQueued))
			run = r.settle(run.ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.firstCalls()).To(Equal([]string{"a", "b", "c"}))
			Expect(r.rec.input("b", 0)).To(Equal(node.Values{"text": "hello"}))
			Expect(outputOf(r.record(run.ID, "b"))).To(Equal(map[string]any{"again": "hello"}))
			Expect(r.rec.input("c", 0)).To(BeEmpty(), `a "then" line carries no data`)
			Expect(r.rec.keys).To(ContainElement("wf:" + run.ID + ":b:0"))
			Expect(r.rec.events[0]).To(HaveKeyWithValue("subject", "hi"), "the received data is in the Env, not the inputs")
			types := r.eventTypes(run.ID)
			Expect(types[0]).To(Equal(engine.EventRunQueued))
			Expect(types).To(ContainElements(engine.EventRunStarted, engine.EventStepStarted, engine.EventStepDone))
			Expect(types[len(types)-1]).To(Equal(engine.EventRunEnded))
		})

		It("pins the version a run started with", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{})}))
			run := r.start(ctx, w, nil)
			w.Steps = append(w.Steps, fake("b", fakeConfig{}))
			r.save(w)
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.callsOf("b", 0)).To(BeZero())
		})

		It("joins exclusive paths: the step after them runs once, from the path taken", func() {
			r := newRig()
			pass := fakeConfig{In: []fields.Field{text("v")}, Out: []fields.Field{text("o")}, Echo: map[string]string{"o": "v"}}
			w := r.save(flow([]workflows.Step{
				fake("p", fakeConfig{Out: []fields.Field{text("yes"), text("no")}, Give: map[string]any{"yes": "taken"}, Skip: []string{"no"}}),
				fake("x", pass), fake("y", pass),
				fake("z", fakeConfig{In: []fields.Field{text("v")}}),
			}, link("p", "yes", "x", "v"), link("p", "no", "y", "v"), link("x", "o", "z", "v"), link("y", "o", "z", "v")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.record(run.ID, "y").Status).To(Equal(workflows.StatusSkipped))
			Expect(r.rec.callsOf("y", 0)).To(BeZero())
			Expect(r.rec.callsOf("z", 0)).To(Equal(1))
			Expect(r.rec.input("z", 0)).To(Equal(node.Values{"v": "taken"}))
		})

		It("skips a step whose sources were all skipped, and the steps after it", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{
				fake("p", fakeConfig{Out: []fields.Field{text("yes")}, Skip: []string{"yes"}}),
				fake("x", takes(text("v"))), fake("after", fakeConfig{}),
			}, link("p", "yes", "x", "v"), then("x", "after")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.record(run.ID, "x").Status).To(Equal(workflows.StatusSkipped))
			Expect(r.record(run.ID, "after").Status).To(Equal(workflows.StatusSkipped))
		})

		It("skips every step after a gate that gave nothing, also one with other lines in", func() {
			r := newRig()
			src := fakeConfig{Out: []fields.Field{text("t")}, Give: map[string]any{"t": "data"}}
			w := r.save(flow([]workflows.Step{
				fake("start", src),
				// A Filter whose conditions did not hold: done, nothing given.
				fake("gate", fakeConfig{In: []fields.Field{text("v")}, Out: []fields.Field{text("passed")}, Skip: []string{"passed"}}),
				fake("then", fakeConfig{}),
				fake("mixed", takes(text("v"))),
				fake("later", takes(text("v"))),
			}, link("start", "t", "gate", "v"),
				then("gate", "then"),
				then("gate", "mixed"), link("start", "t", "mixed", "v"),
				then("then", "later"), link("start", "t", "later", "v")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			for _, id := range []string{"then", "mixed", "later"} {
				Expect(r.record(run.ID, id).Status).To(Equal(workflows.StatusSkipped), id)
				Expect(r.rec.callsOf(id, 0)).To(BeZero(), id)
			}
		})

		It("fails a step that two lines give a value at once", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{
				fake("p", fakeConfig{Out: []fields.Field{text("yes"), text("no")}, Give: map[string]any{"yes": "1", "no": "2"}}),
				fake("z", takes(text("v"))),
			}, link("p", "yes", "z", "v"), link("p", "no", "z", "v")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("got a value from both"))
		})

		It("refuses an output that is not a port", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{GiveExtra: true})}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("not one of its outputs"))
		})

		It("fails a run when a step fails, and starts nothing after it", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Fail: "final"}), fake("b", fakeConfig{})}, then("a", "b")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(Equal(`the step "a" failed: refused`))
			Expect(r.rec.callsOf("b", 0)).To(BeZero())
		})

		It("turns a panic of a kind into a failed step", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Panic: true})}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("boom"))
		})

		It("refuses to start a workflow that is off, unless by hand, and chains that are too long", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{})}))
			Expect(r.e.Enable(ctx, w.ID, false)).To(Succeed())
			_, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID})
			Expect(err).To(MatchError(engine.ErrOff))
			_, err = r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, StartedBy: "u1"})
			Expect(err).NotTo(HaveOccurred())
			_, err = r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, StartedBy: "u1", Hops: engine.MaxHops + 1})
			Expect(err).To(MatchError(engine.ErrTooManyHops))
		})

		It("runs the steps one hop further in the chain of reactions that started the run", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{})}))
			run, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, Trace: "ev-first", Hops: 3})
			Expect(err).NotTo(HaveOccurred())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			own, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID})
			Expect(err).NotTo(HaveOccurred())
			Expect(r.settle(own.ID).Status).To(Equal(workflows.StatusDone))
			r.rec.mu.Lock()
			defer r.rec.mu.Unlock()
			Expect(r.rec.chains).To(Equal([]contract.EventChain{{Trace: "ev-first", Hops: 4}, {Trace: own.ID, Hops: 1}}))
		})
	})

	Describe("for each item", func() {
		list := fields.Field{Path: "people", Type: fields.List, Items: fields.Text}
		source := func(n int) workflows.Step {
			people := make([]any, n)
			for i := range people {
				people[i] = string(rune('a' + i%26))
			}
			return fake("src", fakeConfig{Out: []fields.Field{list}, Give: map[string]any{"people": people}})
		}
		perItem := func(c fakeConfig, e workflows.Each, mods ...func(*workflows.Step)) workflows.Step {
			c.In = []fields.Field{text("who")}
			c.Out = []fields.Field{text("hello")}
			c.Echo = map[string]string{"hello": "who"}
			return fake("each", c, append(mods, withEach(e))...)
		}

		It("runs the step once per item, at most 50, a few at a time, and gives a list", func() {
			r := newRig(func(o *engine.Options) {})
			w := flow([]workflows.Step{source(60), perItem(fakeConfig{Sleep: 5 * time.Millisecond}, workflows.Each{Field: "who", Parallel: 3})},
				link("src", "people", "each", "who"))
			w.Limits.MaxStepsPerRun = 100
			w = r.save(w)
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.attempts(run.ID, "each")).To(HaveLen(engine.EachCap))
			Expect(r.rec.peakOf("each")).To(BeNumerically("<=", 3))
			rec := r.record(run.ID, "each")
			Expect(rec.Items).To(Equal(50))
			Expect(outputOf(rec)["hello"]).To(HaveLen(50))
			Expect(outputOf(rec)["hello"].([]any)[1]).To(Equal("b"))
			capped := r.events(run.ID, engine.EventItemsCapped)
			Expect(capped).To(HaveLen(1))
			Expect(string(capped[0].Data)).To(MatchJSON(`{"total":60,"cap":50}`))
		})

		It("does not run an item that an earlier step left out (null), and skips the steps after when no item is left", func() {
			r := newRig()
			src := fake("src", fakeConfig{Out: []fields.Field{list}, Give: map[string]any{"people": []any{"a", nil, "c", nil}}})
			w := r.save(flow([]workflows.Step{src, perItem(fakeConfig{}, workflows.Each{Field: "who"})}, link("src", "people", "each", "who")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.callsOf("each", 0)).To(Equal(1))
			Expect(r.rec.callsOf("each", 1)).To(BeZero(), "a left-out item does not run")
			Expect(r.rec.callsOf("each", 2)).To(Equal(1))
			Expect(r.rec.callsOf("each", 3)).To(BeZero(), "a left-out item does not run")
			Expect(outputOf(r.record(run.ID, "each"))).To(Equal(map[string]any{"hello": []any{"a", nil, "c", nil}}))

			r2 := newRig()
			none := fake("src", fakeConfig{Out: []fields.Field{list}, Give: map[string]any{"people": []any{nil, nil}}})
			w2 := r2.save(flow([]workflows.Step{none, perItem(fakeConfig{}, workflows.Each{Field: "who"}), fake("after", fakeConfig{})},
				link("src", "people", "each", "who"), then("each", "after")))
			run2 := r2.settle(r2.start(ctx, w2, nil).ID)
			Expect(run2.Status).To(Equal(workflows.StatusDone))
			Expect(r2.rec.callsOf("each", 0)).To(BeZero())
			Expect(r2.record(run2.ID, "after").Status).To(Equal(workflows.StatusSkipped))
		})

		It("gives empty lists for an empty list", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{source(0), perItem(fakeConfig{}, workflows.Each{Field: "who"})}, link("src", "people", "each", "who")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(outputOf(r.record(run.ID, "each"))).To(Equal(map[string]any{"hello": []any{}}))
		})

		It("closes the steps after a gate run for each item of an empty list: no item passed", func() {
			r := newRig()
			asGate := func(s *workflows.Step) { s.Kind = "fakegate" }
			w := r.save(flow([]workflows.Step{source(0), perItem(fakeConfig{}, workflows.Each{Field: "who"}, asGate), fake("after", fakeConfig{})},
				link("src", "people", "each", "who"), then("each", "after")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.record(run.ID, "after").Status).To(Equal(workflows.StatusSkipped))
			Expect(r.rec.callsOf("after", 0)).To(BeZero())
		})

		It("stops the other items when one fails, by default", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{source(5), perItem(fakeConfig{Fail: "final", FailItems: []int{1}}, workflows.Each{Field: "who"})},
				link("src", "people", "each", "who")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("1 of 5 items failed"))
			Expect(r.attempts(run.ID, "each")).To(HaveLen(2), "items run one at a time and stop after the failure")
		})

		It("goes on with the other items when told to, with null for the failed one", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{source(3), perItem(fakeConfig{Fail: "final", FailItems: []int{1}}, workflows.Each{Field: "who", OnFail: workflows.OnFailContinue})},
				link("src", "people", "each", "who")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			rec := r.record(run.ID, "each")
			Expect(outputOf(rec)["hello"]).To(Equal([]any{"a", nil, "c"}))
			Expect(rec.Error).To(ContainSubstring("1 of 3 items failed"))
		})

		It("asks once for all the items", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{source(4), perItem(fakeConfig{Effects: node.Effects{Sends: true}}, workflows.Each{Field: "who", Parallel: 4}, withAsk(workflows.Ask{}))},
				link("src", "people", "each", "who")))
			run := r.start(ctx, w, nil)
			r.passes(5)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
			Expect(r.events(run.ID, engine.EventApprovalAsked)).To(HaveLen(1))
			a := approvalFor(r, run.ID, "each")
			Expect(string(a.Payload)).To(ContainSubstring(`"items":4`))
			ok, err := r.e.Answer(ctx, a.ID, workflows.AnswerApproved, "u1", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.attempts(run.ID, "each")).To(HaveLen(4))
		})
	})

	Describe("approvals", func() {
		sends := fakeConfig{In: []fields.Field{text("to")}, Out: []fields.Field{text("sent")}, Give: map[string]any{"sent": "yes"}, Effects: node.Effects{Sends: true}}
		graph := func(ask workflows.Ask) workflows.Workflow {
			return flow([]workflows.Step{
				fake("a", fakeConfig{Out: []fields.Field{text("to")}, Give: map[string]any{"to": "sam"}}),
				fake("send", sends, withAsk(ask)),
				fake("after", takes(fields.Field{Path: "r", Type: fields.Record})),
			}, link("a", "to", "send", "to"))
		}

		It("waits for the answer, and the time spent waiting does not count toward the run's limit", func() {
			r := newRig()
			w := graph(workflows.Ask{Wait: 4 * time.Hour})
			w.Limits.RunTimeout = time.Hour
			w = r.save(w)
			run := r.start(ctx, w, nil)
			r.passes(4)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
			Expect(r.rec.callsOf("send", 0)).To(BeZero())
			a := approvalFor(r, run.ID, "send")
			Expect(a.Kind).To(Equal(workflows.ApprovalStep))
			Expect(string(a.Payload)).To(ContainSubstring(`"sam"`))
			pending, _ := r.s.PendingApprovals(ctx, "u1")
			Expect(pending).To(HaveLen(1))
			r.clock.Add(3 * time.Hour)
			r.passes(2)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting), "waiting for a person is not run time")
			ok, err := r.e.Answer(ctx, a.ID, workflows.AnswerApproved, "u1", json.RawMessage(`{"to":"alex"}`))
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			ok, _ = r.e.Answer(ctx, a.ID, workflows.AnswerRejected, "u2", nil)
			Expect(ok).To(BeFalse(), "the first answer counts")
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.input("send", 0)).To(Equal(node.Values{"to": "sam"}), "an edit counts only when the step allows it")
		})

		It("runs with the edited inputs when the step lets the approver edit", func() {
			r := newRig()
			w := r.save(graph(workflows.Ask{CanEdit: true}))
			run := r.start(ctx, w, nil)
			r.passes(3)
			a := approvalFor(r, run.ID, "send")
			_, err := r.e.Answer(ctx, a.ID, workflows.AnswerApproved, "u1", json.RawMessage(`{"to":"alex"}`))
			Expect(err).NotTo(HaveOccurred())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.input("send", 0)).To(Equal(node.Values{"to": "alex"}))
		})

		It("refuses edits for a run that keeps no content, and leaves the request open", func() {
			r := newRig()
			w := r.save(graph(workflows.Ask{CanEdit: true}))
			run := r.start(privacy.WithLevel(ctx, privacy.ZeroRetention), w, nil)
			r.passes(3)
			a := approvalFor(r, run.ID, "send")
			ok, err := r.e.Answer(ctx, a.ID, workflows.AnswerApproved, "u1", json.RawMessage(`{"to":"alex"}`))
			Expect(err).To(MatchError(ContainSubstring("keeps no content")))
			Expect(ok).To(BeFalse())
			got, err := r.s.GetApproval(ctx, a.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Answer).To(BeEmpty())
		})

		It("skips a rejected step, or takes its If rejected output", func() {
			r := newRig()
			w := r.save(graph(workflows.Ask{}))
			run := r.start(ctx, w, nil)
			r.passes(3)
			_, err := r.e.Answer(ctx, approvalFor(r, run.ID, "send").ID, workflows.AnswerRejected, "u1", nil)
			Expect(err).NotTo(HaveOccurred())
			run = r.settle(run.ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.record(run.ID, "send").Status).To(Equal(workflows.StatusSkipped))
			Expect(r.rec.callsOf("send", 0)).To(BeZero())

			r2 := newRig()
			w2 := graph(workflows.Ask{OnRejectOutput: "rejected"})
			w2.Links = append(w2.Links, link("send", "rejected", "after", "r"))
			w2 = r2.save(w2)
			run2 := r2.start(ctx, w2, nil)
			r2.passes(3)
			_, err = r2.e.Answer(ctx, approvalFor(r2, run2.ID, "send").ID, workflows.AnswerRejected, "u1", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(r2.settle(run2.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r2.rec.input("after", 0)).To(Equal(node.Values{"r": map[string]any{"to": "sam"}}))
			Expect(r2.record(run2.ID, "send").Skip).To(Equal([]string{"sent"}))
		})

		It("stops the run, or skips the step, when nobody answers in time", func() {
			r := newRig()
			w := r.save(graph(workflows.Ask{Wait: time.Hour, IfNoAnswer: workflows.IfNoAnswerStop}))
			run := r.start(ctx, w, nil)
			r.passes(3)
			r.clock.Add(2 * time.Hour)
			run = r.settle(run.ID)
			Expect(run.Status).To(Equal(workflows.StatusStopped))
			Expect(run.Error).To(ContainSubstring("in time"))
			a := approvalFor(r, run.ID, "send")
			Expect(a.Answer).To(Equal(workflows.AnswerTimedOut))

			r2 := newRig()
			w2 := r2.save(graph(workflows.Ask{Wait: time.Hour}))
			run2 := r2.start(ctx, w2, nil)
			r2.passes(3)
			r2.clock.Add(2 * time.Hour)
			run2 = r2.settle(run2.ID)
			Expect(run2.Status).To(Equal(workflows.StatusDone))
			Expect(r2.record(run2.ID, "send").Error).To(Equal(engine.ReasonNoAnswer))
		})

		It("writes a skipped approval to the run's events when the server switch is on", func() {
			var off atomic.Bool
			r := newRig(func(o *engine.Options) { o.Policy = engine.Rules{Off: off.Load} })
			off.Store(true)
			w := r.save(flow([]workflows.Step{fake("send", sends, withAsk(workflows.Ask{}))}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			skipped := r.events(run.ID, engine.EventApprovalSkipped)
			Expect(skipped).To(HaveLen(1))
			Expect(string(skipped[0].Data)).To(ContainSubstring(engine.ReasonApprovalsOff))
			Expect(r.events(run.ID, engine.EventApprovalAsked)).To(BeEmpty())

			// run2 is queued while the switch is on, and the switch is off
			// when its step starts.
			run2 := r.start(ctx, w, nil)
			off.Store(false)
			r.passes(3)
			Expect(r.run(run2.ID).Status).To(Equal(workflows.StatusWaiting), "the switch is read before each step")
		})

		It("runs a step that sends straight through, unattended, when its approval is not on", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{
				fake("a", fakeConfig{Out: []fields.Field{text("to")}, Give: map[string]any{"to": "sam"}}),
				fake("send", fakeConfig{In: []fields.Field{text("to")}, Out: []fields.Field{text("sent")}, Give: map[string]any{"sent": "yes"},
					Effects: node.Effects{Sends: true, Deletes: true}}),
			}, link("a", "to", "send", "to")))
			Expect(w.Enabled).To(BeTrue())
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusDone), "nobody is asked")
			Expect(r.rec.callsOf("send", 0)).To(Equal(1))
			Expect(r.events(run.ID, engine.EventApprovalAsked)).To(BeEmpty())
			Expect(r.events(run.ID, engine.EventApprovalSkipped)).To(BeEmpty())
			pending, _ := r.s.PendingApprovals(ctx, "u1")
			Expect(pending).To(BeEmpty())
		})

		It("still waits on a step whose approval is on, in a run started by hand too", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("send", sends, withAsk(workflows.Ask{}))}))
			run := r.start(ctx, w, nil)
			r.passes(3)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
			Expect(r.rec.callsOf("send", 0)).To(BeZero())

			byHand, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, StartedBy: "u1"})
			Expect(err).NotTo(HaveOccurred())
			r.passes(3)
			Expect(r.run(byHand.ID).Status).To(Equal(workflows.StatusWaiting))

			d := engine.Rules{}.Decide(ctx, engine.Subject{Effects: node.Effects{Sends: true}})
			Expect(d).To(Equal(engine.Decision{}), "a step that did not opt in never asks")
			d = engine.Rules{}.Decide(ctx, engine.Subject{Asks: true})
			Expect(d.Ask).To(BeTrue(), "a step that opted in asks, whatever it can do")
		})
	})

	Describe("waits", func() {
		It("resumes a waiting step on a signal, sent from anywhere", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true, Out: []fields.Field{text("x")}, Give: map[string]any{"x": "done"}}), fake("b", fakeConfig{})}, then("a", "b")))
			run := r.start(ctx, w, nil)
			r.passes(3)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
			Expect(r.attempts(run.ID, "a")[0].Status).To(Equal(workflows.StatusWaiting))
			Expect(r.e.Signal(ctx, run.ID, "a", 0, node.Signal{Type: node.SignalDone})).To(Succeed())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.signals["a:0"]).To(Equal(`done:{"chat":"c1"}`))
			Expect(r.events(run.ID, engine.EventSignalUsed)).To(HaveLen(1))
		})

		It("hands outputs given from outside to the waiting step, once", func() {
			var ended []workflows.Run
			r := newRig(func(o *engine.Options) {
				o.Ended = func(_ context.Context, run workflows.Run) { ended = append(ended, run) }
			})
			w := r.save(flow([]workflows.Step{
				fake("a", fakeConfig{Wait: true, Out: []fields.Field{text("answer")}}),
				fake("b", fakeConfig{In: []fields.Field{text("t")}}),
			}, link("a", "answer", "b", "t")))
			run := r.start(ctx, w, nil)
			Expect(r.e.Give(ctx, run.ID, "a", 0, node.Values{"answer": "x"})).To(MatchError(engine.ErrNotWaiting))
			r.passes(3)
			Expect(r.e.Give(ctx, run.ID, "a", 0, node.Values{"answer": "hi"})).To(Succeed())
			Expect(r.e.Give(ctx, run.ID, "a", 0, node.Values{"answer": "again"})).To(MatchError(engine.ErrGiven))
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.input("b", 0)).To(Equal(node.Values{"t": "hi"}))
			n := 0
			for _, sr := range r.attempts(run.ID, "a") {
				if sr.Attempt != engine.GivenAttempt {
					n++
				}
			}
			Expect(n).To(Equal(1), "the given record is not an attempt")
			Expect(ended).To(HaveLen(1))
			Expect(ended[0].Status).To(Equal(workflows.StatusDone))
		})

		It("keeps given outputs of a zero-retention run in memory only", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true, Out: []fields.Field{text("answer")}})}))
			run := r.start(privacy.WithLevel(ctx, privacy.ZeroRetention), w, nil)
			r.passes(3)
			Expect(r.e.Give(ctx, run.ID, "a", 0, node.Values{"answer": "secret"})).To(Succeed())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			recs, err := r.s.StepRuns(ctx, run.ID)
			Expect(err).NotTo(HaveOccurred())
			for _, sr := range recs {
				Expect(string(sr.Output)).NotTo(ContainSubstring("secret"))
			}
		})

		It("fails a zero-retention run whose outputs were given on another frontend", func() {
			s, _ := store.NewJSON("")
			rec := newRecorder()
			clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
			leader, other := newRigOn(s, rec, clock), newRigOn(s, rec, clock)
			w := leader.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true, Out: []fields.Field{text("answer")}})}))
			run := leader.start(privacy.WithLevel(ctx, privacy.ZeroRetention), w, nil)
			leader.passes(3)
			Expect(other.e.Give(ctx, run.ID, "a", 0, node.Values{"answer": "secret"})).To(Succeed())
			got := leader.settle(run.ID)
			Expect(got.Status).To(Equal(workflows.StatusFailed))
			Expect(got.Error).To(Equal(engine.ReasonDetailsLost))
		})

		It("tells the host when a run is stopped by hand", func() {
			var ended []string
			r := newRig(func(o *engine.Options) {
				o.Ended = func(_ context.Context, run workflows.Run) { ended = append(ended, run.ID) }
			})
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true})}))
			run := r.start(ctx, w, nil)
			r.passes(2)
			Expect(r.e.Stop(ctx, run.ID)).To(Succeed())
			Expect(ended).To(Equal([]string{run.ID}))
		})

		It("resumes a waiting step with a timeout at its deadline", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true, WaitFor: 30 * time.Minute})}))
			run := r.start(ctx, w, nil)
			r.passes(3)
			Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
			r.clock.Add(31 * time.Minute)
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
			Expect(r.rec.signals["a:0"]).To(HavePrefix("timeout:"))
		})
	})

	Describe("retries", func() {
		It("tries again a step whose add-on was not available, after the backoff", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Fail: "unavailable", FailTimes: 2, Effects: node.Effects{Writes: true}}, withRetry(2, time.Minute))}))
			run := r.start(ctx, w, nil)
			r.passes(4)
			Expect(r.rec.callsOf("a", 0)).To(Equal(1), "waits for the backoff")
			r.clock.Add(time.Minute)
			r.passes(3)
			r.clock.Add(2 * time.Minute)
			run = r.settle(run.ID)
			Expect(run.Status).To(Equal(workflows.StatusDone))
			Expect(r.attempts(run.ID, "a")).To(HaveLen(3))
			Expect(r.events(run.ID, engine.EventStepRetry)).To(HaveLen(2))
			Expect(r.rec.keys).To(HaveEach("wf:"+run.ID+":a:0"), "the same key on every try")
		})

		It("does not try again an unclear failure of a step that writes and is not idempotent", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Fail: "unclear", Effects: node.Effects{Writes: true}}, withRetry(3, 0))}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("Not retried: it may already have happened"))
			Expect(r.rec.callsOf("a", 0)).To(Equal(1))
		})

		It("tries again an unclear failure of an idempotent step, and never a refusal", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{
				fake("a", fakeConfig{Fail: "unclear", FailTimes: 1, Effects: node.Effects{Writes: true, Idempotent: true}}, withRetry(1, 0)),
				fake("b", fakeConfig{Fail: "final"}, withRetry(3, 0)),
			}, then("a", "b")))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(r.rec.callsOf("a", 0)).To(Equal(2))
			Expect(r.rec.callsOf("b", 0)).To(Equal(1))
			Expect(run.Status).To(Equal(workflows.StatusFailed))
		})
	})

	Describe("limits", func() {
		It("ends a step at its time limit, as an unclear failure", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Block: true}, func(s *workflows.Step) { s.TimeLimit = 20 * time.Millisecond })}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("longer than its time limit"))
		})

		It("ends a run past its time limit", func() {
			r := newRig()
			w := flow([]workflows.Step{fake("a", fakeConfig{Wait: true})})
			w.Limits.RunTimeout = time.Hour
			w = r.save(w)
			run := r.start(ctx, w, nil)
			r.passes(3)
			r.clock.Add(2 * time.Hour)
			run = r.settle(run.ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("longer than its limit"))
			Expect(r.attempts(run.ID, "a")[0].Status).To(Equal(workflows.StatusStopped))
		})

		It("ends a run at its limit of steps", func() {
			r := newRig()
			w := flow([]workflows.Step{fake("a", fakeConfig{}), fake("b", fakeConfig{}), fake("c", fakeConfig{})}, then("a", "b"), then("b", "c"))
			w.Limits.MaxStepsPerRun = 2
			w = r.save(w)
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("limit of 2 steps"))
		})

		It("runs at most the parallel limit of steps at once", func() {
			r := newRig()
			slow := fakeConfig{Sleep: 10 * time.Millisecond}
			w := flow([]workflows.Step{fake("a", slow), fake("b", slow), fake("c", slow), fake("d", slow)})
			w.Limits.MaxParallel = 2
			w = r.save(w)
			run := r.start(ctx, w, nil)
			Expect(r.e.Pass(ctx)).To(Succeed())
			Expect(r.attempts(run.ID, "a")).To(HaveLen(1))
			Expect(r.attempts(run.ID, "b")).To(HaveLen(1))
			Expect(r.attempts(run.ID, "c")).To(BeEmpty())
			Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
		})

		It("fails a value over the budget", func() {
			r := newRig()
			w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Out: []fields.Field{text("big")}, Big: engine.ValueBudget + 1})}))
			run := r.settle(r.start(ctx, w, nil).ID)
			Expect(run.Status).To(Equal(workflows.StatusFailed))
			Expect(run.Error).To(ContainSubstring("larger than 256 KiB"))
			_, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, Input: map[string]any{"x": strings.Repeat("y", engine.ValueBudget)}})
			Expect(err).To(MatchError(engine.ErrTooLarge))
		})
	})

})

var _ = Describe("Stopping a run", func() {
	It("stops what waits and cancels what runs", func() {
		ctx := context.Background()
		r := newRig()
		w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Block: true}), fake("b", fakeConfig{Wait: true})}))
		run := r.start(ctx, w, nil)
		Expect(r.e.Pass(ctx)).To(Succeed())
		Eventually(func() int { return r.rec.callsOf("b", 0) }).Should(Equal(1))
		Expect(r.e.Pass(ctx)).To(Succeed()) // b's wait is recorded
		Expect(r.e.Stop(ctx, run.ID)).To(Succeed())
		Expect(r.e.Pass(ctx)).To(Succeed()) // cancels a
		r.e.Drain()
		Expect(r.e.Pass(ctx)).To(Succeed()) // records a as stopped
		got := r.run(run.ID)
		Expect(got.Status).To(Equal(workflows.StatusStopped))
		Expect(got.Error).To(Equal(engine.ReasonStopped))
		Expect(r.attempts(run.ID, "a")[0].Status).To(Equal(workflows.StatusStopped))
		Expect(r.attempts(run.ID, "b")[0].Status).To(Equal(workflows.StatusStopped))
	})

	It("keeps a run stopped that a person stops while a pass moves it on", func() {
		ctx := context.Background()
		s, _ := store.NewJSON("")
		hooked := &stopDuringPass{Store: s}
		var ended atomic.Int32
		r := newRigOn(hooked, newRecorder(), &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)},
			func(o *engine.Options) { o.Ended = func(context.Context, workflows.Run) { ended.Add(1) } })
		w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true}), fake("b", fakeConfig{})}, then("a", "b")))
		run := r.start(ctx, w, nil)
		r.passes(2)
		Expect(r.run(run.ID).Status).To(Equal(workflows.StatusWaiting))

		// The next pass has read the run as waiting when the stop lands.
		hooked.stop = func() { Expect(r.e.Stop(ctx, run.ID)).To(Succeed()) }
		r.passes(2)
		got := r.run(run.ID)
		Expect(got.Status).To(Equal(workflows.StatusStopped))
		Expect(got.Error).To(Equal(engine.ReasonStopped))
		Expect(r.events(run.ID, engine.EventRunEnded)).To(HaveLen(1))
		Expect(ended.Load()).To(Equal(int32(1)))
	})
})

// stopDuringPass runs stop once, the first time a pass reads the step runs
// after stop is set: between the pass's read of the run and its writes.
type stopDuringPass struct {
	store.Store
	stop func()
}

func (s *stopDuringPass) StepRuns(ctx context.Context, runID string) ([]workflows.StepRun, error) {
	if f := s.stop; f != nil {
		s.stop = nil
		f()
	}
	return s.Store.StepRuns(ctx, runID)
}

var _ = Describe("Restart and leadership", func() {
	ctx := context.Background()

	It("counts a step that ran on a stopped server as interrupted, and retries it when that is safe", func() {
		s, _ := store.NewJSON("")
		rec := newRecorder()
		clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		r1 := newRigOn(s, rec, clock)
		w := r1.save(flow([]workflows.Step{
			fake("read", fakeConfig{BlockFirst: true}, withRetry(1, 0)),
		}))
		run := r1.start(ctx, w, nil)
		Expect(r1.e.Pass(ctx)).To(Succeed())
		Eventually(func() int { return rec.callsOf("read", 0) }).Should(Equal(1))
		r1.e.Close() // the server stops: the record stays running

		Expect(r1.attempts(run.ID, "read")[0].Status).To(Equal(workflows.StatusRunning))
		r2 := newRigOn(s, rec, clock)
		got := r2.settle(run.ID)
		Expect(got.Status).To(Equal(workflows.StatusDone))
		atts := r2.attempts(run.ID, "read")
		Expect(atts).To(HaveLen(2), "a step that changes nothing is tried again")
		Expect(atts[0].Status).To(Equal(workflows.StatusFailed))
		Expect(atts[0].Error).To(ContainSubstring("the server stopped while the step ran"))
	})

	It("does not try again a step that sends and was interrupted", func() {
		s, _ := store.NewJSON("")
		rec := newRecorder()
		clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		r1 := newRigOn(s, rec, clock, func(o *engine.Options) { o.Policy = engine.Rules{Off: func() bool { return true }} })
		w := r1.save(flow([]workflows.Step{fake("send", fakeConfig{Block: true, Effects: node.Effects{Sends: true}}, withRetry(3, 0))}))
		run := r1.start(ctx, w, nil)
		Expect(r1.e.Pass(ctx)).To(Succeed())
		Eventually(func() int { return rec.callsOf("send", 0) }).Should(Equal(1))
		r1.e.Close()
		r2 := newRigOn(s, rec, clock, func(o *engine.Options) { o.Policy = engine.Rules{Off: func() bool { return true }} })
		got := r2.settle(run.ID)
		Expect(got.Status).To(Equal(workflows.StatusFailed))
		Expect(got.Error).To(ContainSubstring("Not retried: it may already have happened"))
		Expect(rec.callsOf("send", 0)).To(Equal(1))
	})

	It("keeps waiting steps and approvals across a restart, on a store on disk", func() {
		dir := GinkgoT().TempDir()
		s, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		rec := newRecorder()
		clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		r1 := newRigOn(s, rec, clock)
		w := r1.save(flow([]workflows.Step{
			fake("a", fakeConfig{Wait: true}),
			fake("send", fakeConfig{Effects: node.Effects{Sends: true}}, withAsk(workflows.Ask{})),
		}))
		run := r1.start(ctx, w, nil)
		r1.passes(3)
		r1.e.Close()

		s2, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		r2 := newRigOn(s2, rec, clock)
		r2.passes(2)
		Expect(r2.run(run.ID).Status).To(Equal(workflows.StatusWaiting))
		Expect(r2.e.Signal(ctx, run.ID, "a", 0, node.Signal{Type: node.SignalDone})).To(Succeed())
		_, err = r2.e.Answer(ctx, approvalFor(r2, run.ID, "send").ID, workflows.AnswerApproved, "u1", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(r2.settle(run.ID).Status).To(Equal(workflows.StatusDone))
	})

	It("fails a run that keeps no details when it would go on in another process", func() {
		s, _ := store.NewJSON("")
		rec := newRecorder()
		clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		r1 := newRigOn(s, rec, clock)
		w := r1.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true})}))
		run, err := r1.e.Start(privacy.WithLevel(ctx, privacy.ZeroRetention), engine.StartRequest{WorkflowID: w.ID})
		Expect(err).NotTo(HaveOccurred())
		r1.passes(2)
		r1.e.Close()
		r2 := newRigOn(s, rec, clock)
		got := r2.settle(run.ID)
		Expect(got.Status).To(Equal(workflows.StatusFailed))
		Expect(got.Error).To(Equal(engine.ReasonDetailsLost))
	})

	It("advances runs on the leading frontend only, and a new leader takes over", func() {
		s, _ := store.NewJSON("")
		rec := newRecorder()
		clock := &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		var leader atomic.Int32
		leader.Store(1)
		var used [3]atomic.Int32
		mk := func(n int32) *rig {
			return newRigOn(s, rec, clock, func(o *engine.Options) {
				o.Tick = 5 * time.Millisecond
				o.Lead = func(context.Context) bool { return leader.Load() == n }
				o.Env = func(r workflows.Run) node.Env {
					if r.ID != "" {
						used[n].Add(1)
					}
					return node.Env{}
				}
			})
		}
		f1, f2 := mk(1), mk(2)
		rctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go f1.e.Run(rctx)
		go f2.e.Run(rctx)
		DeferCleanup(func() { f1.e.Close(); f2.e.Close() })

		w := f2.save(flow([]workflows.Step{fake("a", fakeConfig{Wait: true}), fake("b", fakeConfig{})}, then("a", "b")))
		run := f2.start(ctx, w, nil) // started on the frontend that does not lead
		Eventually(func() workflows.Status { return f1.run(run.ID).Status }).Should(Equal(workflows.StatusWaiting))
		Expect(used[2].Load()).To(BeZero())

		leader.Store(2)
		time.Sleep(50 * time.Millisecond) // the old leader sees it at its next tick
		Expect(f1.e.Signal(ctx, run.ID, "a", 0, node.Signal{Type: node.SignalDone})).To(Succeed())
		f2.e.Notify()
		Eventually(func() workflows.Status { return f2.run(run.ID).Status }).Should(Equal(workflows.StatusDone))
		Expect(used[2].Load()).To(BeNumerically(">", 0), "the new leader resumed the run")
	})
})

var _ = Describe("Events and retention", func() {
	ctx := context.Background()

	It("follows the events of a run until its end, waking on new ones", func() {
		r := newRig()
		w := r.save(flow([]workflows.Step{fake("a", fakeConfig{}), fake("b", fakeConfig{})}, then("a", "b")))
		run := r.start(ctx, w, nil)
		f := r.e.Follow(run.ID, 0)
		defer f.Close()
		evs, err := f.Next(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs[0].Type).To(Equal(engine.EventRunQueued))
		got := make(chan []string, 1)
		go func() {
			defer GinkgoRecover()
			var types []string
			for {
				evs, err := f.Next(ctx)
				if err == io.EOF {
					got <- types
					return
				}
				Expect(err).NotTo(HaveOccurred())
				for _, ev := range evs {
					types = append(types, ev.Type)
				}
			}
		}()
		r.settle(run.ID)
		var types []string
		Eventually(got).Should(Receive(&types))
		Expect(types[0]).To(Equal(engine.EventRunStarted))
		Expect(types[len(types)-1]).To(Equal(engine.EventRunEnded))
		// A new follower replays from a seq.
		f2 := r.e.Follow(run.ID, 0)
		defer f2.Close()
		all, err := f2.Next(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(all)).To(Equal(len(types) + 1))
		_, err = f2.Next(ctx)
		Expect(err).To(Equal(io.EOF))
	})

	It("waits for the last event of a finished run although an old notice is pending", func() {
		r := newRig(func(o *engine.Options) { o.FollowPoll = 5 * time.Second })
		Expect(r.s.CreateRun(ctx, workflows.Run{ID: "r1", WorkflowID: "w1", Version: 1, Owner: "u1",
			Status: workflows.StatusDone, Created: r.clock.Now()})).To(Succeed())
		_, err := r.s.AppendEvent(ctx, workflows.RunEvent{RunID: "r1", Type: engine.EventRunStarted})
		Expect(err).NotTo(HaveOccurred())
		f := r.e.Follow("r1", 0)
		defer f.Close()
		r.e.Wake("r1") // the notice of the event that the follower reads now
		evs, err := f.Next(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(evs).To(HaveLen(1))

		// The status is written before the last event: the follower must
		// not end before that event comes.
		next := make(chan []workflows.RunEvent, 1)
		go func() {
			defer GinkgoRecover()
			evs, err := f.Next(ctx)
			Expect(err).NotTo(HaveOccurred())
			next <- evs
		}()
		time.Sleep(100 * time.Millisecond)
		_, err = r.s.AppendEvent(ctx, workflows.RunEvent{RunID: "r1", Type: engine.EventRunEnded})
		Expect(err).NotTo(HaveOccurred())
		r.e.Wake("r1")
		var got []workflows.RunEvent
		Eventually(next).Should(Receive(&got))
		Expect(got).To(HaveLen(1))
		Expect(got[0].Type).To(Equal(engine.EventRunEnded))
	})

	It("calls the notice hook for each event, for the bus", func() {
		var n atomic.Int32
		r := newRig(func(o *engine.Options) { o.Notice = func(string) { n.Add(1) } })
		w := r.save(flow([]workflows.Step{fake("a", fakeConfig{})}))
		run := r.settle(r.start(ctx, w, nil).ID)
		Expect(int(n.Load())).To(Equal(len(r.eventTypes(run.ID))))
	})

	It("clears run details after the workflow's keep time and keeps the metadata", func() {
		r := newRig()
		w := r.save(flow([]workflows.Step{fake("a", fakeConfig{Out: []fields.Field{text("x")}, Give: map[string]any{"x": "SECRET-OUT"}})}))
		run := r.settle(r.start(ctx, w, map[string]any{"q": "SECRET-IN"}).ID)
		Expect(r.run(run.ID).Input).NotTo(BeEmpty())
		r.clock.Add(23 * time.Hour)
		Expect(r.e.Sweep(ctx)).To(Succeed())
		Expect(r.run(run.ID).Input).NotTo(BeEmpty())
		r.clock.Add(2 * time.Hour)
		Expect(r.e.Sweep(ctx)).To(Succeed())
		got := r.run(run.ID)
		Expect(got.Input).To(BeEmpty())
		Expect(got.Status).To(Equal(workflows.StatusDone))
		Expect(r.record(run.ID, "a").Output).To(BeEmpty())
		Expect(r.record(run.ID, "a").Status).To(Equal(workflows.StatusDone))
		Expect(r.eventTypes(run.ID)).NotTo(BeEmpty())
	})

	It("keeps no details after the run for a workflow that keeps none", func() {
		r := newRig()
		w := flow([]workflows.Step{fake("a", fakeConfig{Out: []fields.Field{text("x")}, Give: map[string]any{"x": "v"}})})
		w.KeepDetails = 0
		w = r.save(w)
		run := r.settle(r.start(ctx, w, map[string]any{"q": "v"}).ID)
		Expect(run.Status).To(Equal(workflows.StatusDone))
		Expect(r.run(run.ID).Input).To(BeEmpty())
		Expect(r.record(run.ID, "a").Output).To(BeEmpty())
		for _, a := range r.attempts(run.ID, "a") {
			Expect(a.Output).To(BeEmpty())
			Expect(a.Input).To(BeEmpty())
		}
	})

	It("writes no content of an incognito run, and still runs it", func() {
		dir := GinkgoT().TempDir()
		s, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		r := newRigOn(s, newRecorder(), &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)})
		w := r.save(flow([]workflows.Step{
			fake("a", fakeConfig{Out: []fields.Field{text("x")}, FromEvent: map[string]string{"x": "q"}}),
			fake("send", fakeConfig{In: []fields.Field{text("v")}, Effects: node.Effects{Sends: true}}, withAsk(workflows.Ask{})),
		}, link("a", "x", "send", "v")))
		run, err := r.e.Start(privacy.WithLevel(ctx, privacy.ZeroRetention), engine.StartRequest{WorkflowID: w.ID, Input: map[string]any{"q": "SENTINEL-IN"}})
		Expect(err).NotTo(HaveOccurred())
		r.passes(3)
		_, err = r.e.Answer(ctx, approvalFor(r, run.ID, "send").ID, workflows.AnswerApproved, "u1", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(r.settle(run.ID).Status).To(Equal(workflows.StatusDone))
		Expect(r.rec.input("send", 0)).To(Equal(node.Values{"v": "SENTINEL-IN"}))
		raw, err := os.ReadFile(filepath.Join(dir, "workflows.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("SENTINEL"))
		Expect(string(raw)).To(ContainSubstring(privacy.NameZeroRetention))
	})

	It("tests one step without writing anything", func() {
		r := newRig()
		w := r.save(flow([]workflows.Step{fake("send", fakeConfig{In: []fields.Field{{Path: "x", Type: fields.Text, Example: "ex"}}, Effects: node.Effects{Sends: true}}, withAsk(workflows.Ask{}))}))
		in, err := r.e.TestInputs(ctx, w, "send")
		Expect(err).NotTo(HaveOccurred())
		Expect(in).To(Equal(node.Values{"x": "ex"}))
		res, err := r.e.TestStep(ctx, w, "send", in)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(Equal(node.Values{"tested": true, "echo": "ex"}))
		runs, _ := r.s.ListRuns(ctx, w.ID, 0)
		Expect(runs).To(BeEmpty())
		Expect(r.rec.callsOf("send", 0)).To(BeZero())
		_, err = r.e.TestStep(ctx, w, "nope", nil)
		Expect(err).To(HaveOccurred())
	})
})
