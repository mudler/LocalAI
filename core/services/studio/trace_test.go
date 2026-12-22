package studio_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// noTraceStore is a store that cannot keep a trace.
type noTraceStore struct {
	store.Store
	tries *atomic.Int32
}

func (s noTraceStore) PutTrace(context.Context, string, string, session.TurnTrace) error {
	s.tries.Add(1)
	return errors.New("disk full")
}

// traceReadStore notes how the recorder reads.
type traceReadStore struct {
	store.Store
	one    *atomic.Int32
	budget *atomic.Int64 // the longest deadline of a read, in nanoseconds
}

func (s traceReadStore) TurnTrace(ctx context.Context, principal, id string, n int) (session.TurnTrace, bool, error) {
	s.one.Add(1)
	left := time.Hour
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	s.budget.Store(max(s.budget.Load(), int64(left)))
	return s.Store.TurnTrace(ctx, principal, id, n)
}

var _ = Describe("the trace recorder", func() {
	var on atomic.Bool

	BeforeEach(func() { on.Store(true) })

	service := func(opts ...func(*studio.Deps)) (*studio.Service, *studiotest.ToolHarness) {
		return newToolService(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Say: "ok"}}
		}, append([]func(*studio.Deps){func(d *studio.Deps) { d.TraceCapture = on.Load }}, opts...)...)
	}
	run := func(svc *studio.Service, id, text string) {
		GinkgoHelper()
		sent(svc, alice, id, text)
		idle(svc, alice, id)
	}
	traces := func(svc *studio.Service, id string) []session.TurnTrace {
		GinkgoHelper()
		out, err := svc.TracesForTest(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	turns := func(ts []session.TurnTrace) []int {
		var out []int
		for _, t := range ts {
			out = append(out, t.Turn)
		}
		return out
	}
	step := func(text string) session.TraceStep {
		return session.TraceStep{Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: text}}}
	}
	texts := func(t session.TurnTrace) []string {
		var out []string
		for _, s := range t.Segments {
			out = append(out, s.Messages[0].Content)
		}
		return out
	}

	It("records nothing while the setting is off, also with none set", func() {
		on.Store(false)
		svc, h := service()
		id := create(svc, alice)
		run(svc, id, "one")
		Expect(traces(svc, id)).To(BeEmpty())
		Expect(h.TraceSinks(id)).To(BeEmpty(), "the harness is not asked to report at all")

		unset, _ := newToolService(func(workspace.Actor, string) []studiotest.ToolStep { return nil })
		id = create(unset, alice)
		run(unset, id, "one")
		Expect(traces(unset, id)).To(BeEmpty())
	})

	It("records one trace per turn, and reads the setting at each request", func() {
		on.Store(false)
		svc, _ := service()
		id := create(svc, alice)
		run(svc, id, "one")
		on.Store(true)
		run(svc, id, "two")
		run(svc, id, "three")
		ts := traces(svc, id)
		Expect(turns(ts)).To(Equal([]int{2, 3}))
		Expect(texts(ts[0])).To(HaveExactElements(ContainSubstring("two")))
		Expect(texts(ts[1])).To(HaveExactElements(ContainSubstring("three")))
		on.Store(false)
		run(svc, id, "four")
		Expect(turns(traces(svc, id))).To(Equal([]int{2, 3}))
	})

	It("exports a trace by reading one turn at a time", func() {
		var one atomic.Int32
		var budget atomic.Int64
		svc, _ := service(func(d *studio.Deps) { d.Store = traceReadStore{Store: d.Store, one: &one, budget: &budget} })
		id := create(svc, alice)
		run(svc, id, "one")
		run(svc, id, "two")
		one.Store(0)

		head, each, err := svc.Trace(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(head.Captured).To(BeTrue())
		Expect(one.Load()).To(BeEquivalentTo(1), "only the first turn is read before the caller takes them")
		var got []int
		Expect(each(func(t session.TurnTrace) error {
			got = append(got, t.Turn)
			Expect(one.Load()).To(BeEquivalentTo(len(got)))
			return nil
		})).To(Succeed())
		Expect(got).To(Equal([]int{1, 2}))
	})

	DescribeTable("records nothing of an incognito chat",
		func(level privacy.Level) {
			svc, h := service()
			rec, err := svc.CreateAs(privacy.WithLevel(context.Background(), level), alice, studio.CreateInput{Model: "m"}, studio.Origin{})
			Expect(err).NotTo(HaveOccurred())
			run(svc, rec.ID, "secret")
			Expect(h.Sent(rec.ID)).NotTo(BeEmpty())
			Expect(traces(svc, rec.ID)).To(BeEmpty())
		},
		Entry("memory off", privacy.MemoryOff),
		Entry("zero retention", privacy.ZeroRetention),
	)

	It("does not fail a turn when the store cannot keep the trace", func() {
		tries := &atomic.Int32{}
		svc, _ := service(func(d *studio.Deps) { d.Store = noTraceStore{Store: d.Store, tries: tries} })
		id := create(svc, alice)
		run(svc, id, "one")
		Expect(tries.Load()).To(BeNumerically(">", 0))
		Expect(turn(svc, alice, id).Last).To(Equal(store.TurnDone))
	})

	It("gives no sink outside a turn", func() {
		svc, h := service()
		id := create(svc, alice)
		run(svc, id, "one")
		tracer := h.Tracer(id)
		Expect(tracer).NotTo(BeNil())
		Expect(tracer()).To(BeNil())
	})

	It("keeps a late report in the turn that made the request", func() {
		svc, h := service()
		id := create(svc, alice)
		run(svc, id, "one")
		run(svc, id, "two")
		h.TraceSinks(id)[0](step("late"))
		ts := traces(svc, id)
		Expect(turns(ts)).To(Equal([]int{1, 2}))
		Expect(texts(ts[0])).To(HaveExactElements(ContainSubstring("one"), Equal("late")))
		Expect(texts(ts[1])).To(HaveExactElements(ContainSubstring("two")))
	})

	DescribeTable("drops a late report of a turn that was removed",
		func(cut func(*studio.Service, string)) {
			svc, h := service()
			id := create(svc, alice)
			run(svc, id, "one")
			run(svc, id, "two")
			cut(svc, id)
			idle(svc, alice, id)
			h.TraceSinks(id)[1](step("late"))
			ts := traces(svc, id)
			Expect(turns(ts)).To(Equal([]int{1, 3}))
			Expect(texts(ts[1])).NotTo(ContainElement("late"))
			// The turns after the cut are recorded and take late reports.
			h.TraceSinks(id)[2](step("late of the new turn"))
			Expect(texts(traces(svc, id)[1])).To(ContainElement("late of the new turn"))
		},
		Entry("by regenerate", func(svc *studio.Service, id string) {
			GinkgoHelper()
			_, err := svc.Regenerate(context.Background(), alice, id)
			Expect(err).NotTo(HaveOccurred())
		}),
		Entry("by an edit", func(svc *studio.Service, id string) {
			GinkgoHelper()
			es, err := svc.Messages(context.Background(), alice, id, 0, 0)
			Expect(err).NotTo(HaveOccurred())
			var seq int64
			for _, e := range es {
				if e.Role == session.RoleUser {
					seq = e.Seq
				}
			}
			_, err = svc.EditAndRerun(context.Background(), alice, id, seq, "two again")
			Expect(err).NotTo(HaveOccurred())
		}),
	)

	It("keeps every step of reports that arrive at once", func() {
		svc, h := service()
		id := create(svc, alice)
		run(svc, id, "one")
		sink := h.TraceSinks(id)[0]
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() { sink(step(fmt.Sprintf("step %d", i))) })
		}
		wg.Wait()
		Expect(traces(svc, id)[0].Segments).To(HaveLen(17))
	})

	It("drops a late report of a turn that another frontend removed", func() {
		shared, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		use := func(d *studio.Deps) { d.Store = shared }
		first, h := service(use)
		second, _ := service(use)
		id := create(first, alice)
		run(first, id, "one")
		run(first, id, "two")
		_, err = second.Regenerate(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		idle(second, alice, id)
		h.TraceSinks(id)[1](step("late"))
		ts := traces(first, id)
		Expect(turns(ts)).To(Equal([]int{1, 3}))
		Expect(texts(ts[1])).NotTo(ContainElement("late"))
	})

	It("reads the one turn it writes, within a few seconds", func() {
		one, budget := &atomic.Int32{}, &atomic.Int64{}
		svc, h := service(func(d *studio.Deps) { d.Store = traceReadStore{Store: d.Store, one: one, budget: budget} })
		id := create(svc, alice)
		run(svc, id, "one")
		h.TraceSinks(id)[0](step("more"))
		Expect(one.Load()).To(BeEquivalentTo(2))
		Expect(time.Duration(budget.Load())).To(BeNumerically("<=", 5*time.Second))
	})

	It("stops reading a turn whose trace is full", func() {
		one, budget := &atomic.Int32{}, &atomic.Int64{}
		svc, h := service(func(d *studio.Deps) { d.Store = traceReadStore{Store: d.Store, one: one, budget: budget} })
		id := create(svc, alice)
		run(svc, id, "one")
		sink := h.TraceSinks(id)[0]
		sink(step(strings.Repeat("x", 5<<20)))
		sink(step("after"))
		sink(step("after that"))
		Expect(one.Load()).To(BeEquivalentTo(2), "the first report and the one that filled it")
		ts := traces(svc, id)
		Expect(ts[0].Truncated).To(BeTrue())
		Expect(ts[0].Segments).To(HaveLen(1))
	})

	It("keeps no lock of a deleted chat", func() {
		svc, h := service()
		id := create(svc, alice)
		run(svc, id, "one")
		Expect(svc.HasTraceStateForTest(id)).To(BeTrue())
		Expect(svc.Delete(context.Background(), alice, id)).To(Succeed())
		Expect(svc.HasTraceStateForTest(id)).To(BeFalse())
		h.TraceSinks(id)[0](step("late"))
		Expect(svc.HasTraceStateForTest(id)).To(BeFalse())
	})

	// spawning runs a parent whose second message starts a sub-agent in each
	// of its turns.
	spawning := func() (*studio.Service, *studiotest.ToolHarness) {
		return newToolService(func(a workspace.Actor, text string) []studiotest.ToolStep {
			for _, n := range []string{"one", "two"} {
				if strings.HasSuffix(text, "spawn "+n) {
					return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"task ` + n + `","wait":true}`}, {Say: "done"}}
				}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}, func(d *studio.Deps) { d.TraceCapture = on.Load })
	}
	kidOf := func(svc *studio.Service, parent, task string) string {
		GinkgoHelper()
		for _, k := range childrenOf(svc, alice, parent) {
			if strings.Contains(k.Title, task) {
				return k.ID
			}
		}
		Fail("no sub-agent for " + task)
		return ""
	}

	It("drops the traces of the sub-agents of a deleted chat", func() {
		svc, h := spawning()
		id := create(svc, alice)
		run(svc, id, "spawn one")
		kid := kidOf(svc, id, "task one")
		idle(svc, alice, kid)
		Expect(traces(svc, kid)).NotTo(BeEmpty())
		Expect(svc.Delete(context.Background(), alice, id)).To(Succeed())
		Expect(traces(svc, kid)).To(BeEmpty())
		h.TraceSinks(kid)[0](step("late"))
		Expect(traces(svc, kid)).To(BeEmpty())
		Expect(svc.Messages(context.Background(), alice, kid, 0, 0)).NotTo(BeEmpty(), "the transcript stays")
	})

	It("drops the traces of the sub-agents spawned in removed turns only", func() {
		svc, h := spawning()
		id := create(svc, alice)
		run(svc, id, "spawn one")
		first := kidOf(svc, id, "task one")
		run(svc, id, "spawn two")
		second := kidOf(svc, id, "task two")
		idle(svc, alice, first)
		idle(svc, alice, second)
		Expect(traces(svc, second)).NotTo(BeEmpty())

		_, err := svc.Regenerate(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		idle(svc, alice, id)

		Expect(traces(svc, second)).To(BeEmpty())
		h.TraceSinks(second)[0](step("late"))
		Expect(traces(svc, second)).To(BeEmpty())
		Expect(traces(svc, first)).NotTo(BeEmpty())
		Expect(svc.Messages(context.Background(), alice, second, 0, 0)).NotTo(BeEmpty(), "the transcript stays")
	})

	It("records a turn that a chat worker runs", func() {
		svc, _ := service()
		id := create(svc, alice)
		reply := svc.ServeStart(context.Background(), workerctl.ChatStartRequest{Principal: alice, ChatID: id, Text: "from a trigger"})
		Expect(reply.Error).To(BeEmpty())
		idle(svc, alice, id)
		Expect(turns(traces(svc, id))).To(Equal([]int{1}))
	})
})
