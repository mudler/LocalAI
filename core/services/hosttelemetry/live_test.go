// SPDX-License-Identifier: MIT

package hosttelemetry

import (
	"encoding/json"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Live worker throughput", func() {
	var h *Hub
	var c *clock
	BeforeEach(func() { h, c = newHub() })
	tick := func() { c.add(time.Second) }
	check := func(p *LivePoint, total, mean float64, active int) {
		GinkgoHelper()
		Expect(p.Coverage).To(Equal("complete"))
		Expect(p.AsOf).To(Equal(c.now().UTC()))
		Expect(p.WindowSeconds).To(Equal(10))
		Expect(p.OutputTPS).To(HaveValue(BeNumerically("~", total, 0.00001)))
		Expect(p.PerStreamTPS).To(HaveValue(BeNumerically("~", mean, 0.00001)))
		Expect(p.Generating).To(HaveValue(Equal(active)))
	}
	It("counts all streams before completion, then ages out one stream at a time", func() {
		streams := []*LiveStream{h.StartLive("w", "a"), h.StartLive("w", "a"), h.StartLive("w", "b"), h.StartLive("w", "b")}
		for i := 1; i <= 10; i++ {
			for _, s := range streams {
				s.Observe(int64(i*20), false)
			}
			tick()
		}
		check(h.Live("w", ""), 80, 20, 4)
		check(h.Live("w", "b"), 40, 20, 2)
		streams[3].Finish(200)
		check(h.Live("w", ""), 80, 20, 3)
		for i := 1; i <= 10; i++ {
			for _, s := range streams[:3] {
				s.Observe(int64(200+i*20), true)
			}
			tick()
			check(h.Live("w", ""), 80-2*float64(i), 20, 3)
		}
		Expect(h.History("w", time.Hour).Points).To(BeEmpty())
		Expect(h.Intervals("w", HistoryInterval)).To(BeEmpty())
	})
	It("weights each speed by stream-seconds and excludes prefill", func() {
		a, b := h.StartLive("w", "a"), h.StartLive("w", "b")
		a.Observe(200, true)
		c.add(5 * time.Second)
		b.Observe(50, true)
		c.add(5 * time.Second)
		check(h.Live("w", ""), 25, 250.0/15, 2)
		b.Finish(50)
		check(h.Live("w", ""), 25, 250.0/15, 1)
		check(h.Live("w", "b"), 5, 10, 0)
	})
	It("clips fractional intervals and keeps stalled streams generating", func() {
		s := h.StartLive("w", "a")
		c.add(250 * time.Millisecond)
		s.Observe(100, false)
		c.add(5 * time.Second)
		s.Finish(0)
		c.add(4750 * time.Millisecond)
		check(h.Live("w", ""), 10, 20, 0)
		stall := h.StartLive("w", "a")
		stall.Observe(1, false)
		c.add(11 * time.Second)
		check(h.Live("w", ""), 0, 0, 1)
		stall.Finish(0)
		stall.Finish(99)
		stall.Observe(42, true)
		c.add(10 * time.Second)
		p := h.Live("w", "")
		Expect(p.OutputTPS).To(HaveValue(BeZero()))
		Expect(p.PerStreamTPS).To(BeNil())
		Expect(p.InFlight).To(HaveValue(BeZero()))
	})
	It("warms after restart and reports waiting separately from output", func() {
		c.add(9 * time.Second)
		Expect(h.Live("w", "").Coverage).To(Equal("warming"))
		h.StartLive("w", "a")
		tick()
		p := h.Live("w", "")
		Expect(p.OutputTPS).To(HaveValue(BeZero()))
		Expect(p.PerStreamTPS).To(BeNil())
		Expect(p.Generating).To(HaveValue(BeZero()))
		Expect(p.InFlight).To(HaveValue(Equal(1)))
		c.add(900 * time.Millisecond)
		h = NewWithClock(c.now)
		c.add(10 * time.Second)
		p = h.Live("w", "")
		Expect(p.Coverage).To(Equal("warming"))
		raw, err := json.Marshal(p)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"output_tps":null`))
		tick()
		Expect(h.Live("w", "").Coverage).To(Equal("complete"))
	})
	It("accounts for positive deltas only, including the final difference", func() {
		s := h.StartLive("w", "a")
		for _, n := range []int64{1, 1, 5, 3, 8} {
			s.Observe(n, false)
		}
		c.add(10 * time.Second)
		check(h.Live("w", ""), .8, .8, 1)
		s.Finish(8)
		check(h.Live("w", ""), .8, .8, 0)
		s = h.StartLive("w", "a")
		s.Observe(5, false)
		c.add(9 * time.Second)
		s.Finish(7)
		tick()
		check(h.Live("w", ""), .7, 7.0/9, 0)
		s = h.StartLive("w", "a")
		s.Observe(8, false)
		tick()
		s.Finish(6)
		tick()
		Expect(h.Live("w", "").OutputTPS).To(BeNil())
	})
	It("leaves gaps for mixed coverage and never backfills final-only counts", func() {
		s := h.StartLive("w", "a")
		s.Observe(200, false)
		other := h.StartLive("w", "b")
		other.Observe(0, true)
		c.add(10 * time.Second)
		p := h.Live("w", "")
		Expect(p.OutputTPS).To(BeNil())
		Expect(p.Generating).To(HaveValue(Equal(2)))
		Expect(h.Live("w", "b").Coverage).To(Equal("unavailable"))
		check(h.Live("w", "a"), 20, 20, 1)
		other.Finish(999)
		tick()
		Expect(h.Live("w", "").OutputTPS).To(BeNil())
		c.add(9 * time.Second)
		check(h.Live("w", ""), 0, 0, 1)
		h.StartLive("w", "a").Finish(999)
		tick()
		Expect(h.Live("w", "").OutputTPS).To(BeNil())
	})
	It("distinguishes an unobservable first output from prefill", func() {
		s := h.StartLive("w", "m")
		s.Unobservable()
		c.add(10 * time.Second)
		p := h.Live("w", "")
		Expect(p.Coverage).To(Equal("unavailable"))
		Expect(p.InFlight).To(HaveValue(Equal(1)))
		Expect(p.Generating).To(BeNil())
		s.Observe(0, true)
		s.Finish(100)
		tick()
		p = h.Live("w", "")
		Expect(p.Generating).To(HaveValue(BeZero()))
		Expect(p.OutputTPS).To(BeNil())
	})
	It("keeps live queries and publication safe during concurrent callbacks", func() {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				s := h.StartLive("w", "m")
				for n := int64(1); n <= 200; n++ {
					s.Observe(n, false)
					h.Live("w", "")
					h.LiveBatch("a")
				}
				s.Finish(200)
			})
		}
		wg.Wait()
		c.add(10 * time.Second)
		p := h.Live("w", "")
		Expect(p.OutputTPS).To(HaveValue(Equal(80.0)))
		Expect(p.InFlight).To(HaveValue(BeZero()))
	})
	It("bounds state and recovers after overflow", func() {
		requests := make([]*LiveStream, maxLiveStreams+1)
		for i := range requests {
			requests[i] = h.StartLive("w", "a")
		}
		c.add(10 * time.Second)
		p := h.Live("w", "")
		Expect(p.Generating).To(BeNil())
		Expect(p.OutputTPS).To(BeNil())
		for _, s := range requests {
			s.Finish(0)
		}
		c.add(time.Hour)
		history := h.LiveHistory("w")
		Expect(history).To(HaveLen(60))
		Expect(history[0].AsOf).To(Equal(c.now().Add(-59 * time.Second)))
		Expect(history[59].OutputTPS).To(HaveValue(BeZero()))
	})
	It("merges each peer once, handles dropped heartbeats, and rejects stale delivery", func() {
		b := NewWithClock(c.now)
		h.SetLivePeers([]string{"b"})
		b.SetLivePeers([]string{"a"})
		for _, hub := range []*Hub{h, b} {
			for range 2 {
				hub.StartLive("w", "m").Observe(200, false)
			}
		}
		var old LiveBatch
		for range 10 {
			tick()
			old = h.LiveBatch("a")
			b.MergeLive(old)
			b.MergeLive(old)
			h.MergeLive(b.LiveBatch("b"))
		}
		for _, hub := range []*Hub{h, b} {
			check(hub.Live("w", ""), 80, 20, 4)
		}
		c.add(3 * time.Second)
		b.MergeLive(old)
		p := b.Live("w", "")
		Expect(p.Coverage).To(Equal("partial"))
		Expect(p.Generating).To(BeNil())
		Expect(p.OutputTPS).To(BeNil())
		b.SetLivePeers([]string{})
		c.add(9 * time.Second)
		Expect(b.Live("w", "").OutputTPS).To(BeNil())
		tick()
		check(b.Live("w", ""), 0, 0, 2)
	})
	DescribeTable("marks the uncertain interval when a frontend joins after warmup", func(early bool) {
		h.SetLivePeers([]string{})
		c.add(10 * time.Second)
		h.SetLivePeers([]string{})
		Expect(h.Live("w", "").Coverage).To(Equal("complete"))
		b := NewWithClock(c.now)
		b.StartLive("w", "m").Observe(999, false)
		tick()
		if early {
			h.MergeLive(b.LiveBatch("b"))
			p := h.Live("w", "")
			Expect(p.Coverage).To(Equal("partial"))
			Expect(p.OutputTPS).To(BeNil())
			Expect(p.Generating).To(BeNil())
			Expect(h.LiveBatch("a").Rows).To(BeEmpty())
		}
		c.add(4 * time.Second)
		h.SetLivePeers([]string{"b"})
		history := h.LiveHistory("w")
		Expect(history[54].Coverage).To(Equal("complete"))
		for _, p := range history[55:] {
			Expect(p.Coverage).To(Equal("partial"))
			Expect(p.OutputTPS).To(BeNil())
		}
		s := b.StartLive("w", "m")
		s.Observe(100, false)
		for range 9 {
			tick()
			h.MergeLive(b.LiveBatch("b"))
			Expect(h.Live("w", "").OutputTPS).To(BeNil())
		}
		tick()
		h.MergeLive(b.LiveBatch("b"))
		check(h.Live("w", ""), 10, 5, 2)
	}, Entry("before membership refresh", true), Entry("without an early heartbeat", false))
	It("gives only the newest batch a second to arrive, including the chart", func() {
		h.SetLivePeers([]string{"b"})
		for range 10 {
			tick()
			h.MergeLive(LiveBatch{Origin: "b", End: c.now().Unix()})
		}
		tick()
		p := h.Live("w", "")
		Expect(p.Coverage).To(Equal("complete"))
		Expect(p.AsOf).To(Equal(c.now().Add(-time.Second)))
		Expect(h.LiveHistory("w")[59]).To(Equal(*p))
		tick()
		Expect(h.Live("w", "").Coverage).To(Equal("partial"))
		h.MergeLive(LiveBatch{Origin: "b", End: c.now().Unix()})
		h.MergeLive(LiveBatch{Origin: "b", End: c.now().Unix() - 1})
		Expect(h.Live("w", "").Coverage).To(Equal("partial"))
	})
	It("replaces a duplicate contribution and marks malformed or overflowing rows unknown", func() {
		h.SetLivePeers([]string{"b"})
		for range 10 {
			tick()
			h.MergeLive(LiveBatch{Origin: "b", End: c.now().Unix()})
		}
		batch := LiveBatch{Origin: "b", End: c.now().Unix(), Rows: []LiveRow{{Node: "w", LiveCounters: LiveCounters{Tokens: 100}}}}
		h.MergeLive(batch)
		Expect(h.Live("w", "").OutputTPS).To(HaveValue(Equal(10.0)))
		batch.Rows[0].Tokens = 1 << 62
		h.MergeLive(batch)
		tick()
		Expect(h.Live("w", "").OutputTPS).To(BeNil())
		h.SetLivePeers([]string{})
		s := h.StartLive("w", "m")
		s.Observe(1<<62, false)
		c.add(10 * time.Second)
		Expect(h.Live("w", "").OutputTPS).To(BeNil())
	})
})
