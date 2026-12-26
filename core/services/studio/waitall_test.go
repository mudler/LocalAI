package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/loops"
)

// jobList is the output of a tool that lists jobs: id and status of each one,
// with a counter that differs at every call.
func jobList(progress int, statuses ...string) string {
	items := []map[string]any{}
	for i := 0; i+1 < len(statuses); i += 2 {
		items = append(items, map[string]any{"id": statuses[i], "status": statuses[i+1], "bytes": progress})
	}
	raw, err := json.Marshal(map[string]any{"jobs": items})
	Expect(err).NotTo(HaveOccurred())
	return string(raw)
}

var _ = Describe("wait_for until=all", func() {
	ctx := context.Background()

	start := func(args string, src *source) (*loopRig, string) {
		r := newLoopRig(armScript(args), studio.LoopOptions{}, src.tools("list_downloads"))
		chat := create(r.svc, alice)
		sent(r.svc, alice, chat, "arm")
		idle(r.svc, alice, chat)
		return r, chat
	}
	armed := func(args string, src *source) (*loopRig, string, loops.Loop) {
		r, chat := start(args, src)
		res := r.h.ResultsFor("wait_for")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(BeNil(), "%v", res[0].Err)
		list, err := r.host.List(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		return r, chat, list[0]
	}
	// check advances to the next check; woken runs the model after it.
	check := func(r *loopRig) {
		r.sh.clock.Advance(time.Minute)
		r.pass()
	}
	woken := func(r *loopRig, chat, id string) string {
		r.sh.clock.Advance(time.Second)
		r.pass()
		r.settled(id)
		texts := r.h.Sent(chat)
		Expect(texts).To(HaveLen(2))
		return texts[1]
	}

	const three = `{"tool":"list_downloads","until":"all","items":"jobs","where":{"id":["a","b","c"]},` +
		`"field":"status","equals":["completed"],"wake_on":["failed"],"every":"1m","timeout":"10m",` + waitThen + `}`

	It("ignores progress and wakes once every selected item matches", func() {
		src := &source{out: jobList(1, "a", "running", "b", "running", "c", "running", "other", "running")}
		r, chat, l := armed(three, src)
		r.pass()
		got := r.get(l.ID)
		Expect([]int{got.Watch.Matched, got.Watch.Total}).To(Equal([]int{0, 3}))
		Expect(got.Watch.Outcome).To(Equal(loops.OutcomeNotYet))

		src.set(jobList(2, "a", "completed", "b", "running", "c", "running", "other", "failed"), nil)
		check(r)
		got = r.get(l.ID)
		Expect(got.Watch.Wake).To(BeEmpty(), "an item that is not selected, or progress, woke the model")
		Expect([]int{got.Watch.Matched, got.Watch.Total}).To(Equal([]int{1, 3}))
		Expect(got.Reason).To(ContainSubstring("1 of 3"))

		src.set(jobList(3, "a", "completed", "b", "completed", "c", "completed", "other", "running"), nil)
		check(r)
		text := woken(r, chat, l.ID)
		Expect(text).To(ContainSubstring("the condition was met"))
		Expect(text).To(ContainSubstring("all 3 selected items match"))
		Expect(r.get(l.ID).Watch.End).To(Equal(loops.EndMet))
	})

	It("wakes at once on a wake_on value, says the condition was not met and names the item", func() {
		src := &source{out: jobList(1, "a", "running", "b", "running", "c", "running")}
		r, chat, l := armed(three, src)
		r.pass()
		src.set(jobList(2, "a", "completed", "b", "failed", "c", "running"), nil)
		check(r)
		text := woken(r, chat, l.ID)
		Expect(text).To(ContainSubstring("the condition was NOT met"))
		Expect(text).To(ContainSubstring("id=b (status=failed)"))
		Expect(text).NotTo(ContainSubstring("id=c (status"))
		Expect(r.get(l.ID).Watch.End).To(Equal(loops.EndNotMet))
	})

	It("wakes when a listed value that was there disappears", func() {
		src := &source{out: jobList(1, "a", "running", "b", "running", "c", "running")}
		r, chat, l := armed(three, src)
		r.pass()
		src.set(jobList(2, "a", "completed", "c", "completed"), nil)
		check(r)
		text := woken(r, chat, l.ID)
		Expect(text).To(ContainSubstring("the condition was NOT met"))
		Expect(text).To(ContainSubstring("no longer in the list: id=b"))
		Expect(r.get(l.ID).Watch.End).To(Equal(loops.EndNotMet))
	})

	It("does not report success while a listed value was never there", func() {
		src := &source{out: jobList(1, "a", "completed", "b", "completed")}
		r, chat, l := armed(three, src)
		r.pass()
		got := r.get(l.ID)
		Expect(got.Watch.Wake).To(BeEmpty())
		Expect([]int{got.Watch.Matched, got.Watch.Total}).To(Equal([]int{2, 3}))
		r.sh.clock.Advance(time.Hour)
		r.pass()
		Expect(woken(r, chat, l.ID)).To(ContainSubstring("not in the list: id=c"))
		Expect(r.get(l.ID).Watch.End).To(Equal(loops.EndTimedOut))
	})

	const every = `{"tool":"list_downloads","until":"all","items":"jobs","field":"status","equals":["completed","skipped"],"every":"1m",` + waitThen + `}`

	It("keeps polling an empty or absent list, without a failed check", func() {
		src := &source{out: `{}`}
		r, _, l := armed(every, src)
		r.pass()
		src.set(`{"jobs":[]}`, nil)
		check(r)
		src.set(`{"jobs":null}`, nil)
		check(r)
		got := r.get(l.ID)
		Expect(got.Watch.Errors).To(Equal(0), got.Watch.LastErr)
		Expect(got.Watch.Wake).To(BeEmpty())
	})

	It("wakes, not met, when all the items that were there are gone", func() {
		src := &source{out: jobList(1, "a", "running")}
		r, chat, l := armed(every, src)
		r.pass()
		src.set(`{"jobs":[]}`, nil)
		check(r)
		Expect(woken(r, chat, l.ID)).To(ContainSubstring("the items that were in the list are gone"))
	})

	It("reads the output itself as the list when items is empty", func() {
		src := &source{out: `[{"state":{"done":false}},{"state":{"done":true}}]`}
		r, chat, l := armed(`{"tool":"list_downloads","until":"all","field":"state.done","equals":true,"every":"1m",`+waitThen+`}`, src)
		r.pass()
		Expect(r.get(l.ID).Watch.Matched).To(Equal(1))
		src.set(`[{"state":{"done":true}},{"state":{"done":true}}]`, nil)
		check(r)
		Expect(woken(r, chat, l.ID)).To(ContainSubstring("all 2 selected items match"))
	})

	It("counts output that is not JSON, or not a list, as a failed check", func() {
		src := &source{out: "not json"}
		r, _, l := armed(every, src)
		r.pass()
		Expect(r.get(l.ID).Watch.Errors).To(Equal(1))
		Expect(r.get(l.ID).Watch.LastErr).To(ContainSubstring("not JSON"))
		src.set(`{"jobs":"none"}`, nil)
		check(r)
		Expect(r.get(l.ID).Watch.LastErr).To(ContainSubstring("not a list"))
		src.set("", errors.New("connection refused"))
		check(r)
		Expect(r.get(l.ID).Watch.End).To(Equal(loops.EndSourceFailing))
	})

	It("makes one wait of the same call with the values in another order", func() {
		src := &source{out: jobList(1, "a", "running")}
		reordered := strings.Replace(three, `["a","b","c"]`, `["c","a","b"]`, 1)
		other := strings.Replace(three, `["failed"]`, `["cancelled"]`, 1)
		calls := []string{three, reordered, other}
		r := newLoopRig(armScript(calls[0]), studio.LoopOptions{}, src.tools("list_downloads"))
		chat := create(r.svc, alice)
		for i, want := range []int{1, 1, 2} {
			r.h.Script = armScript(calls[i])
			sent(r.svc, alice, chat, "arm")
			idle(r.svc, alice, chat)
			list, err := r.host.List(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(want), "after call %d", i)
		}
	})

	DescribeTable("refuses bad arguments",
		func(args, why string) {
			r, chat := start(args, &source{out: "[]"})
			res := r.h.ResultsFor("wait_for")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(ContainSubstring(why)))
			list, err := r.host.List(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(BeEmpty())
		},
		Entry("no field", `{"tool":"list_downloads","until":"all","equals":"done",`+waitThen+`}`, "needs field and equals"),
		Entry("empty equals", `{"tool":"list_downloads","until":"all","field":"s","equals":[],`+waitThen+`}`, "needs field and equals"),
		Entry("where without all", `{"tool":"list_downloads","where":{"id":"a"},`+waitThen+`}`, "only for until all"),
		Entry("where is not an object", `{"tool":"list_downloads","until":"all","field":"s","equals":"x","where":"id",`+waitThen+`}`, "where must be an object"),
		Entry("a value that is both", `{"tool":"list_downloads","until":"all","field":"s","equals":"x","wake_on":"x",`+waitThen+`}`, "only one of them"),
	)
})
