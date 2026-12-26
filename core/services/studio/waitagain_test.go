package studio_test

import (
	"context"
	"errors"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// A wait that its own wake-up arms again is one task for the person.
var _ = Describe("a wait armed again by the turn it woke", func() {
	ctx := context.Background()
	const (
		poll  = `{"tool":"list_downloads","arguments":{},"every":"1m","timeout":"10m",` + waitThen + `,"reason":"the downloads"}`
		again = `{"tool":"list_downloads","every":"2m","timeout":"20m",` + waitThen + `,"reason":"the last download"}`
		other = `{"tool":"list_downloads","until":"match","pattern":"done",` + waitThen + `,"reason":"all done"}`
	)
	// rig arms poll in the first turn. steps answers the nth wake-up.
	rig := func(src *source, steps func(n int) []studiotest.ToolStep) (*loopRig, string, string) {
		wakes := 0
		r := newLoopRig(func(_ workspace.Actor, text string) []studiotest.ToolStep {
			switch {
			case text == "arm":
				return []studiotest.ToolStep{{Tool: "wait_for", Args: poll}, {Say: "armed"}}
			case strings.Contains(text, "[Wait ended"):
				wakes++
				return steps(wakes)
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}, studio.LoopOptions{}, src.tools("list_downloads"))
		chat := create(r.svc, alice)
		sent(r.svc, alice, chat, "arm")
		idle(r.svc, alice, chat)
		list, err := r.host.List(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		r.pass() // the baseline
		return r, chat, list[0].ID
	}
	// wake makes the source change and runs the wake-up to its end.
	wake := func(r *loopRig, src *source, id, out string) {
		src.set(out, nil)
		r.sh.clock.Advance(2 * time.Minute)
		before := r.get(id).LastRun
		until("the wake-up", func() bool {
			r.pass()
			return r.get(id).LastRun.After(before)
		})
		r.settled(id)
		r.pass() // the baseline of the next round
	}
	list := func(r *loopRig, chat string) []loops.Loop {
		l, err := r.host.List(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		return l
	}
	rearm := func(args string) func(int) []studiotest.ToolStep {
		return func(int) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "wait_for", Args: args}, {Say: "still waiting"}}
		}
	}

	It("stays one loop, goes on, and keeps the checks it made", func() {
		src := &source{out: "10%"}
		r, chat, id := rig(src, rearm(again))
		wake(r, src, id, "20%")

		got := list(r, chat)
		Expect(got).To(HaveLen(1), "the ended round stayed beside the new one")
		l := got[0]
		Expect(l.ID).To(Equal(id))
		Expect(l.State).To(Equal(loops.StateActive))
		Expect(l.Interval).To(Equal(2 * time.Minute))
		Expect(l.Wait).To(Equal("the last download"))
		Expect(l.Watch.Wake).To(BeEmpty())
		Expect(l.Watch.End).To(BeEmpty())
		Expect(l.Watch.Prior).To(BeNil())
		Expect(l.Watch.EarlierChecks).To(Equal(2))
		Expect(l.Watch.Earlier).To(HaveLen(1))
		Expect(l.Watch.Earlier[0].Checks).To(Equal(2))
		Expect(l.Watch.Earlier[0].End).To(Equal(loops.EndMet))
		Expect(r.h.ResultsFor("wait_for")[1].Out).NotTo(ContainSubstring("already exists"))

		wake(r, src, id, "30%")
		wake(r, src, id, "40%")
		l = r.get(id)
		Expect(list(r, chat)).To(HaveLen(1))
		Expect(l.Watch.Earlier).To(HaveLen(3))
		Expect(l.Watch.EarlierChecks).To(BeNumerically(">=", 4))
	})

	It("ends as one loop when the turn arms nothing more", func() {
		src := &source{out: "10%"}
		r, chat, id := rig(src, func(n int) []studiotest.ToolStep {
			if n == 1 {
				return rearm(poll)(n)
			}
			return []studiotest.ToolStep{{Say: "all done"}}
		})
		wake(r, src, id, "20%")
		wake(r, src, id, "30%")
		got := list(r, chat)
		Expect(got).To(HaveLen(1))
		Expect(got[0].State).To(Equal(loops.StateEnded))
		Expect(got[0].Watch.Earlier).To(HaveLen(1))
	})

	It("keeps a wait on another condition as its own loop", func() {
		src := &source{out: "10%"}
		r, chat, id := rig(src, rearm(other))
		wake(r, src, id, "20%")
		got := list(r, chat)
		Expect(got).To(HaveLen(2))
		Expect(got[0].State).To(Equal(loops.StateEnded))
		Expect(got[1].State).To(Equal(loops.StateActive))
		Expect(got[1].ID).NotTo(Equal(id))
		Expect(got[1].Watch.Earlier).To(BeEmpty())
	})

	It("asks the model again when the turn fails after it armed the wait", func() {
		src := &source{out: "10%"}
		r, chat, id := rig(src, func(n int) []studiotest.ToolStep {
			if n == 1 {
				return []studiotest.ToolStep{{Tool: "wait_for", Args: poll}, {Err: errors.New("the model is gone")}}
			}
			return rearm(poll)(n)
		})
		wake(r, src, id, "20%")
		l := r.get(id)
		Expect(l.Failures).To(Equal(1))
		Expect(l.Watch.Wake).NotTo(BeEmpty(), "the wake-up was lost with the failed turn")
		Expect(l.Watch.Earlier).To(BeEmpty())

		wake(r, src, id, "20%")
		l = r.get(id)
		Expect(list(r, chat)).To(HaveLen(1))
		Expect(l.State).To(Equal(loops.StateActive))
		Expect(l.Watch.Wake).To(BeEmpty())
		Expect(l.Watch.Earlier).To(HaveLen(1))
	})

	It("goes on with its checks while the turn that armed it still runs", func() {
		block := make(chan struct{})
		src := &source{out: "10%"}
		r, _, id := rig(src, func(n int) []studiotest.ToolStep {
			if n == 1 {
				return []studiotest.ToolStep{{Tool: "wait_for", Args: poll}, {Block: block}, {Say: "still waiting"}}
			}
			return []studiotest.ToolStep{{Say: "done"}}
		})
		src.set("20%", nil)
		r.sh.clock.Advance(time.Minute)
		until("the wait to be armed again", func() bool {
			r.pass()
			return len(r.get(id).Watch.Earlier) == 1
		})
		until("a check in the run", func() bool {
			r.pass()
			return r.get(id).Watch.Checks == 1
		})
		src.set("30%", nil)
		r.sh.clock.Advance(time.Minute)
		r.pass()
		l := r.get(id)
		Expect(l.Running).To(BeTrue())
		Expect(l.Watch.Wake).NotTo(BeEmpty())
		close(block)
		until("the second wake-up", func() bool {
			r.pass()
			return r.get(id).State == loops.StateEnded
		})
	})

	It("does not count the rounds against the run limit of a loop", func() {
		src := &source{out: "0"}
		r, _, id := rig(src, rearm(poll))
		for _, out := range []string{"1", "2", "3"} {
			wake(r, src, id, out)
		}
		Expect(r.get(id).Runs).To(Equal(0))
		Expect(r.get(id).State).To(Equal(loops.StateActive))
	})

	It("goes on as one wait for a whole list, and as another one for other items", func() {
		all := func(ids string) string {
			return `{"tool":"list_downloads","until":"all","items":"jobs","where":{"id":[` + ids + `]},"field":"status",` +
				`"equals":["completed"],"wake_on":["failed"],"every":"1m",` + waitThen + `}`
		}
		src := &source{out: jobList(1, "a", "running", "b", "running")}
		r, chat, _ := rig(src, func(n int) []studiotest.ToolStep {
			switch n {
			case 1, 2: // the second arms what the first did
				return rearm(all(`"a","b"`))(n)
			case 3:
				return rearm(all(`"a"`))(n)
			}
			return []studiotest.ToolStep{{Say: "all done"}}
		})
		src.set(jobList(2, "a", "running", "b", "failed"), nil)
		until("the wait for the first item only", func() bool {
			r.sh.clock.Advance(time.Minute)
			r.pass()
			return len(list(r, chat)) == 3
		})
		both := list(r, chat)[1]
		r.settled(both.ID)
		both = r.get(both.ID)
		Expect(both.Watch.Earlier).To(HaveLen(1))
		Expect(both.Watch.Earlier[0].End).To(Equal(loops.EndNotMet))
		Expect(both.State).To(Equal(loops.StateEnded))
		Expect(list(r, chat)[2].Watch.Earlier).To(BeEmpty())
	})

	It("marks the wake-up message with how the wait ended", func() {
		src := &source{out: "10%"}
		r, chat, id := rig(src, rearm(poll))
		wake(r, src, id, "20%")
		var marks []session.LoopMark
		for _, e := range transcript(r.svc, alice, chat) {
			if e.Loop != nil {
				marks = append(marks, *e.Loop)
			}
		}
		Expect(marks).To(HaveLen(1))
		Expect(marks[0].ID).To(Equal(id))
		Expect(marks[0].Wait).To(Equal(&session.WaitMark{End: loops.EndMet, Checks: 2, Reason: "the downloads"}))
	})
})

var _ = Describe("the history of a wait", func() {
	It("keeps the last rounds and counts the checks of all of them", func() {
		w := &loops.Watch{Checks: 2, End: loops.EndMet}
		for range loops.MaxRounds + 5 {
			next := &loops.Watch{Checks: 2, End: loops.EndMet}
			next.Follow(w)
			Expect(next.Prior.Prior).To(BeNil(), "the rounds must not nest")
			w = next
		}
		Expect(w.Earlier).To(HaveLen(loops.MaxRounds))
		Expect(w.EarlierChecks).To(Equal(2 * (loops.MaxRounds + 5)))
	})
})
