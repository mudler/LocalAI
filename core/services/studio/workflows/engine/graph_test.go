package engine_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

func TestEngine(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow engine")
}

func codes(ps []engine.Problem) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Code
	}
	return out
}

var (
	gives  = func(fs ...fields.Field) fakeConfig { return fakeConfig{Out: fs} }
	takes  = func(fs ...fields.Field) fakeConfig { return fakeConfig{In: fs} }
	number = func(path string) fields.Field { return fields.Field{Path: path, Type: fields.Number} }
)

var _ = Describe("Checking a workflow", func() {
	ctx := context.Background()

	It("refuses a loop, a line to a missing step and two steps with one id", func() {
		r := newRig()
		w := flow([]workflows.Step{fake("a", fakeConfig{}), fake("b", fakeConfig{})}, then("a", "b"), then("b", "a"))
		_, ps, err := r.e.Save(ctx, w)
		Expect(err).To(MatchError(engine.ErrProblems))
		Expect(codes(ps)).To(ContainElement("graph.loop"))
		Expect(engine.Fatal(ps)).To(BeTrue())

		ps = r.e.Check(ctx, flow([]workflows.Step{fake("a", fakeConfig{})}, then("a", "zz")))
		Expect(codes(ps)).To(ContainElement("link.unknown_step"))
		ps = r.e.Check(ctx, flow([]workflows.Step{fake("a", fakeConfig{}), fake("a", fakeConfig{})}))
		Expect(codes(ps)).To(ContainElement("step.duplicate_id"))
		ps = r.e.Check(ctx, flow([]workflows.Step{fake("a", fakeConfig{})}, then("a", "a")))
		Expect(codes(ps)).To(ContainElement("link.self"))
	})

	It("checks that a line names a real field and input of matching types", func() {
		r := newRig()
		steps := []workflows.Step{fake("a", gives(text("t"), number("n"))), fake("b", takes(number("x"), text("y")))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "n", "b", "x"), link("a", "t", "b", "y")))).To(BeEmpty())
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "nope", "b", "x"))))).To(ConsistOf("link.unknown_field"))
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "t", "b", "nope"))))).To(ConsistOf("link.unknown_input"))
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "t", "b", "x"))))).To(ConsistOf("link.type"), "text into number")
		Expect(r.e.Check(ctx, flow(steps, link("a", "n", "b", "y")))).To(BeEmpty(), "text takes a number")
		Expect(codes(r.e.Check(ctx, flow(steps, workflows.Link{From: "a", To: "b", Input: "x"})))).To(ConsistOf("link.then_with_input"))
		Expect(r.e.Check(ctx, flow(steps, then("a", "b")))).To(BeEmpty(), `a "then" line carries no data`)
	})

	It("reads a field inside a record output", func() {
		r := newRig()
		rec := fields.Field{Path: "msg", Type: fields.Record, Fields: []fields.Field{text("subject")}}
		steps := []workflows.Step{fake("a", gives(rec)), fake("b", takes(text("s")))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "msg.subject", "b", "s")))).To(BeEmpty())
	})

	It("reads a field of the items of a list as a list, and any path inside an output that declares no fields", func() {
		r := newRig()
		people := fields.Field{Path: "people", Type: fields.List, Items: fields.Record, Fields: []fields.Field{
			{Path: "address", Type: fields.Record, Fields: []fields.Field{text("city")}}}}
		bare := fields.Field{Path: "result", Type: fields.Record}
		steps := []workflows.Step{fake("a", gives(people, bare)),
			fake("b", takes(text("s"), fields.Field{Path: "cities", Type: fields.List, Items: fields.Text}, number("n")))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "people.address.city", "b", "cities")))).To(BeEmpty(), "a list of the cities")
		Expect(r.e.Check(ctx, flow(steps, link("a", "people.address.city", "b", "s")))).To(BeEmpty(), "text takes the list as text")
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "people.address.city", "b", "n"))))).To(ConsistOf("link.type"), "a list is no number")
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "people.name", "b", "s"))))).To(ConsistOf("link.unknown_field"), "the items declare their fields")
		Expect(r.e.Check(ctx, flow(steps, link("a", "result.sender.address", "b", "s")))).To(BeEmpty(), "an output that declares no fields takes any path")
		Expect(r.e.Check(ctx, flow(steps, link("a", "result.count", "b", "n")))).To(BeEmpty(), "and its value is checked when the step runs")
	})

	It("takes the fields an event declares under one name as one record of that name", func() {
		r := newRig()
		from := fields.Field{Path: "message.from", Type: fields.Record, Fields: []fields.Field{text("address")}}
		steps := []workflows.Step{fake("a", gives(text("message.id"), from)),
			fake("b", takes(fields.Field{Path: "message", Type: fields.Any}, text("s"), number("n")))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "message", "b", "message")))).To(BeEmpty())
		Expect(r.e.Check(ctx, flow(steps, link("a", "message.from.address", "b", "s")))).To(BeEmpty())
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "message", "b", "n"))))).To(ConsistOf("link.type"), "a record is no number")
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "mess", "b", "s"))))).To(ConsistOf("link.unknown_field"))
	})

	It("lets a step that reads any value take a list of records", func() {
		r := newRig()
		people := fields.Field{Path: "people", Type: fields.List, Items: fields.Record, Fields: []fields.Field{text("name")}}
		steps := []workflows.Step{fake("a", gives(people)), fake("b", takes(fields.Field{Path: "people", Type: fields.Any}))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "people", "b", "people")))).To(BeEmpty())
	})

	It("lets lines from different paths of one step meet in one input, and no others", func() {
		r := newRig()
		branch := fake("p", gives(text("yes"), text("no")))
		steps := []workflows.Step{branch, fake("x", fakeConfig{In: []fields.Field{text("v")}, Out: []fields.Field{text("o")}}),
			fake("y", fakeConfig{In: []fields.Field{text("v")}, Out: []fields.Field{text("o")}}), fake("z", takes(text("v")))}
		joined := flow(steps, link("p", "yes", "x", "v"), link("p", "no", "y", "v"), link("x", "o", "z", "v"), link("y", "o", "z", "v"))
		Expect(r.e.Check(ctx, joined)).To(BeEmpty())
		direct := flow(steps[:2], link("p", "yes", "x", "v"), link("p", "no", "x", "v"))
		Expect(r.e.Check(ctx, direct)).To(BeEmpty())
		parallel := flow(steps, link("p", "yes", "x", "v"), link("p", "yes", "y", "v"), link("x", "o", "z", "v"), link("y", "o", "z", "v"))
		Expect(codes(r.e.Check(ctx, parallel))).To(ConsistOf("link.input_twice"))
	})

	It("checks the settings of a for-each step", func() {
		r := newRig()
		list := fields.Field{Path: "people", Type: fields.List, Items: fields.Text}
		each := func(e workflows.Each) func(*workflows.Step) {
			return func(s *workflows.Step) { s.Each = &e }
		}
		steps := []workflows.Step{fake("a", gives(list, text("one"))), fake("b", takes(text("who")), each(workflows.Each{Field: "who"}))}
		Expect(r.e.Check(ctx, flow(steps, link("a", "people", "b", "who")))).To(BeEmpty())
		Expect(codes(r.e.Check(ctx, flow(steps, link("a", "one", "b", "who"))))).To(ContainElement("link.type"))
		Expect(codes(r.e.Check(ctx, flow(steps)))).To(ConsistOf("each.unlinked"))
		bad := []workflows.Step{steps[0], fake("b", takes(text("who")), each(workflows.Each{Field: "who", Cap: 51, OnFail: "maybe"}))}
		Expect(codes(r.e.Check(ctx, flow(bad, link("a", "people", "b", "who"))))).To(ConsistOf("each.bad_cap", "each.bad_on_fail"))
		// The outputs of a for-each step are lists.
		after := append(steps, fake("c", takes(fields.Field{Path: "all", Type: fields.List, Items: fields.Text})))
		b := fake("b", fakeConfig{In: []fields.Field{text("who")}, Out: []fields.Field{text("answer")}}, each(workflows.Each{Field: "who"}))
		after[1] = b
		Expect(r.e.Check(ctx, flow(after, link("a", "people", "b", "who"), link("b", "answer", "c", "all")))).To(BeEmpty())
	})

	It("does not make a step that sends or deletes ask: approvals are opt-in", func() {
		send := fake("s", fakeConfig{Effects: node.Effects{Sends: true, Deletes: true}})
		w := flow([]workflows.Step{send})
		r := newRig()
		Expect(r.e.Check(ctx, w)).To(BeEmpty(), "a step without an approval setting has no problem")
		_, ps, err := r.e.Save(ctx, w)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		Expect(r.e.Enable(ctx, "w1", true)).To(Succeed(), "it can be turned on")
		aps := r.e.Approvals(ctx, w)
		Expect(aps["s"]).To(Equal(engine.StepApproval{State: engine.ApprovalNone, Risky: true}))

		asked := flow([]workflows.Step{fake("s", fakeConfig{Effects: node.Effects{Sends: true}}, func(s *workflows.Step) { s.Ask = &workflows.Ask{} })})
		Expect(r.e.Check(ctx, asked)).To(BeEmpty())
		Expect(r.e.Approvals(ctx, asked)["s"].State).To(Equal(engine.ApprovalAsks))

		off := newRig(func(o *engine.Options) { o.Policy = engine.Rules{Off: func() bool { return true }} })
		Expect(off.e.Approvals(ctx, asked)["s"].State).To(Equal(engine.ApprovalSkipped), "the server switch skips an opted-in step")
		Expect(off.e.Approvals(ctx, w)["s"].State).To(Equal(engine.ApprovalNone), "and says nothing of a step that did not ask")
	})

	It("checks the limits, the retries and how long details are kept", func() {
		r := newRig()
		w := flow([]workflows.Step{fake("a", fakeConfig{}, func(s *workflows.Step) { s.Retry = workflows.Retry{Attempts: 4} })})
		w.KeepDetails = time.Hour
		w.Limits.MaxParallel = 99
		Expect(codes(r.e.Check(ctx, w))).To(ConsistOf("step.bad_retry", "workflow.bad_keep_details", "limits.bad_max_parallel"))
	})

	It("passes on the kind's own problems and an unknown kind", func() {
		r := newRig()
		w := flow([]workflows.Step{fake("a", fakeConfig{Problem: "say what"}), {ID: "b", Kind: "nope"}})
		ps := r.e.Check(ctx, w)
		Expect(codes(ps)).To(ConsistOf("fake.problem", "step.bad_config"))
		Expect(ps[0].Step).To(Equal("a"))
	})
	It("refuses a workflow with more steps or lines than the cap", func() {
		r := newRig()
		var steps []workflows.Step
		for i := 0; i <= engine.MaxSteps; i++ {
			steps = append(steps, fake(fmt.Sprintf("s%d", i), fakeConfig{}))
		}
		ps := r.e.Check(ctx, flow(steps))
		Expect(codes(ps)).To(ContainElement("workflow.too_many_steps"))
		Expect(engine.Fatal(ps)).To(BeTrue())

		var links []workflows.Link
		for i := 0; i <= engine.MaxLinks; i++ {
			links = append(links, then("a", "b"))
		}
		ps = r.e.Check(ctx, flow([]workflows.Step{fake("a", fakeConfig{}), fake("b", fakeConfig{})}, links...))
		Expect(codes(ps)).To(ContainElement("workflow.too_many_links"))
		Expect(engine.Fatal(ps)).To(BeTrue())
	})

	It("checks a graph at the caps, with every line into one input, in a short time", func() {
		r := newRig()
		steps := []workflows.Step{fake("sink", takes(text("x")))}
		var links []workflows.Link
		for i := 0; len(steps) < engine.MaxSteps && len(links) < engine.MaxLinks; i++ {
			id := fmt.Sprintf("s%d", i)
			steps = append(steps, fake(id, gives(text("t"))))
			links = append(links, link(id, "t", "sink", "x"))
		}
		// Chain the sources so each pair check walks a long way back.
		for i := 1; i+1 < len(steps) && len(links) < engine.MaxLinks; i++ {
			links = append(links, then(steps[i+1].ID, steps[i].ID))
		}
		start := time.Now()
		ps := r.e.Check(ctx, flow(steps, links...))
		Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
		Expect(len(ps)).To(BeNumerically("<=", engine.MaxLinks), "one problem per line at most")
	})
})
