package gate_test

import (
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/promptcachesvc/gate"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

const (
	mb   = 1_000_000
	link = 117 * mb
)

func entry(sizeMB, tokens int64) workerctl.PromptCacheEntryRef {
	return workerctl.PromptCacheEntryRef{Size: sizeMB * mb, NTokens: tokens}
}

// input is a turn of 17 000 tokens on a node that computes 1 000 per second.
func input(entries ...workerctl.PromptCacheEntryRef) gate.Input {
	return gate.Input{Entries: entries, PromptTokens: 17_000, LocalTPS: 1_000, LinkBps: link, MaxWait: 10 * time.Second}
}

var _ = Describe("Decide", func() {
	DescribeTable("one entry",
		func(sizeMB int64, change func(*gate.Input), outcome string, take []int, waits bool) {
			in := input(entry(sizeMB, 16_000))
			if change != nil {
				change(&in)
			}
			plan := gate.Decide(in)
			Expect(plan.Outcome).To(Equal(outcome))
			Expect(plan.Take).To(Equal(take))
			if waits {
				// The cap, below the 16 s or 17.8 s of a recompute.
				Expect(plan.Wait).To(Equal(10 * time.Second))
			} else {
				Expect(plan.Wait).To(BeZero())
			}
		},
		Entry("waits for a fast transfer", int64(300), nil, "pulled", []int{0}, true),
		Entry("takes nothing slower than the recompute", int64(2400), nil, "slower", nil, false),
		Entry("does not wait without a margin", int64(1500), nil, "background", []int{0}, false),
		Entry("does not wait above the cap", int64(1300), nil, "background", []int{0}, false),
		Entry("does not wait in a new conversation", int64(300),
			func(in *gate.Input) { in.PromptTokens = 200 }, "background", []int{0}, false),
		Entry("does not wait without a prompt size", int64(300),
			func(in *gate.Input) { in.PromptTokens = 0 }, "background", []int{0}, false),
		Entry("does not wait without a link speed", int64(300),
			func(in *gate.Input) { in.LinkBps = 0 }, "background", []int{0}, false),
		Entry("does not wait without any prefill speed", int64(300),
			func(in *gate.Input) { in.LocalTPS = 0 }, "background", []int{0}, false),
		Entry("does not wait without a token count", int64(300),
			func(in *gate.Input) { in.Entries[0].NTokens = 0 }, "background", []int{0}, false),
		Entry("does not wait with no time left", int64(300),
			func(in *gate.Input) { in.MaxWait = 0 }, "background", []int{0}, false),
		Entry("falls back to the speed of the origin node", int64(300),
			func(in *gate.Input) { in.LocalTPS, in.Entries[0].PrefillTPS = 0, 900 }, "pulled", []int{0}, true),
	)

	It("waits only for the entries that fit in the wait together", func() {
		plan := gate.Decide(input(entry(600, 16_000), entry(600, 15_000), entry(600, 14_000)))
		Expect(plan.Take).To(Equal([]int{0}))
		Expect(plan.Wait).To(Equal(10 * time.Second))

		plan = gate.Decide(input(entry(300, 16_000), entry(300, 15_000)))
		Expect(plan.Take).To(Equal([]int{0, 1}))
	})

	It("stops waiting when computing again would have been done", func() {
		in := input(entry(100, 4_000))
		in.PromptTokens = 4_000
		Expect(gate.Decide(in).Wait).To(Equal(4 * time.Second))
	})

	It("waits for an older entry when the newest is too long for the prompt", func() {
		in := input(entry(300, 16_000), entry(20, 1_800))
		in.PromptTokens = 2_000
		plan := gate.Decide(in)
		Expect(plan.Outcome).To(Equal("pulled"))
		Expect(plan.Take).To(Equal([]int{1}))
	})

	It("leaves a slower entry out of a background pull", func() {
		plan := gate.Decide(input(entry(2400, 16_000), entry(1500, 16_000)))
		Expect(plan.Outcome).To(Equal("background"))
		Expect(plan.Take).To(Equal([]int{1}))
	})

	It("matches nothing without entries", func() {
		Expect(gate.Decide(input())).To(Equal(gate.Plan{Outcome: "no_match"}))
	})
})

var _ = Describe("Overrun", func() {
	DescribeTable("projects the transfer from its progress",
		func(elapsed time.Duration, done int64, over bool) {
			Expect(gate.Overrun(elapsed, done, 100*mb, 16*time.Second)).To(Equal(over))
		},
		Entry("too slow", 3*time.Second, int64(10*mb), true),
		Entry("fast enough", time.Second, int64(50*mb), false),
		Entry("nothing moved yet", time.Second, int64(0), false),
	)
})

var _ = Describe("LinkSpeed", func() {
	It("is unknown before the first transfer", func() {
		Expect(new(gate.LinkSpeed).Bps()).To(BeZero())
	})

	It("takes the first transfer and then moves toward the new ones", func() {
		var l gate.LinkSpeed
		l.Observe(100*mb, time.Second)
		Expect(l.Bps()).To(BeNumerically("==", 100*mb))
		l.Observe(200*mb, time.Second)
		Expect(l.Bps()).To(BeNumerically(">", 100*mb))
		Expect(l.Bps()).To(BeNumerically("<", 200*mb))
	})

	It("ignores a transfer that tells no speed", func() {
		var l gate.LinkSpeed
		l.Observe(0, time.Second)
		l.Observe(mb, 0)
		Expect(l.Bps()).To(BeZero())
	})

	It("accepts concurrent use", func() {
		var l gate.LinkSpeed
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				l.Observe(mb, time.Second)
				l.Bps()
			})
		}
		wg.Wait()
		Expect(l.Bps()).To(BeNumerically("==", mb))
	})
})
