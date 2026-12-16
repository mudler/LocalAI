package hosttelemetry

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Histogram", func() {
	It("answers percentiles within one bucket of the exact value", func() {
		var h Histogram
		for v := 1; v <= 100; v++ {
			h.Add(float64(v))
		}
		p50, ok := h.Percentile(50)
		Expect(ok).To(BeTrue())
		Expect(p50).To(BeNumerically("~", 50, 50*0.09))
		p95, _ := h.Percentile(95)
		Expect(p95).To(BeNumerically("~", 95, 95*0.09))
		p5, _ := h.Percentile(5)
		Expect(p5).To(BeNumerically("~", 5, 5*0.09))
	})

	It("adds up so that percentiles of several rows are those of all samples", func() {
		// A slow row of many requests and a fast row of one: the mean of the
		// two medians would be near 500, the true median is near 10.
		var slow, fast, both Histogram
		for range 99 {
			slow.Add(10)
			both.Add(10)
		}
		fast.Add(1000)
		both.Add(1000)
		slow.Merge(fast)
		got, _ := slow.Percentile(50)
		want, _ := both.Percentile(50)
		Expect(got).To(Equal(want))
		Expect(got).To(BeNumerically("~", 10, 1))
		Expect(slow.Count()).To(Equal(uint64(100)))
	})

	It("has no percentile when empty and ignores values that are not positive", func() {
		var h Histogram
		h.Add(0)
		h.Add(-1)
		_, ok := h.Percentile(50)
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("Intervals", func() {
	const five = 5 * time.Minute
	var (
		now time.Time
		hub *Hub
	)
	// start is on a 5-minute boundary.
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	BeforeEach(func() {
		now = start
		hub = NewWithClock(func() time.Time { return now })
	})
	at := func(d time.Duration) { now = start.Add(d) }
	byStart := func(list []Interval) map[time.Duration]Stats {
		out := map[time.Duration]Stats{}
		for _, iv := range list {
			out[iv.Start.Sub(start)] = iv.Stats
		}
		return out
	}

	It("cuts on the clock: the last instant of an interval is its own", func() {
		at(five - time.Nanosecond)
		hub.Tick("n", new(10.0))
		at(five)
		hub.Tick("n", new(30.0))
		got := byStart(hub.Intervals("n", five))
		Expect(got).To(HaveLen(2))
		Expect(got[0].VRAM).To(Equal(Gauge{Sum: 10, N: 1, Max: 10}))
		Expect(got[five].VRAM).To(Equal(Gauge{Sum: 30, N: 1, Max: 30}))
	})

	It("gives a long request that spans intervals its share of tokens and busy time", func() {
		// 1000 tokens over 10 minutes, finishing 12 minutes in: 3 minutes in
		// the first interval, 5 in the second, 2 in the third.
		at(12 * time.Minute)
		hub.Record("n", "m", Sample{CompletionTokens: 1000, GenDuration: 10 * time.Minute, TTFT: 2 * time.Second})
		got := byStart(hub.Intervals("n", five))
		Expect(got[0].Tokens).To(BeNumerically("~", 300, 1e-6))
		Expect(got[five].Tokens).To(BeNumerically("~", 500, 1e-6))
		Expect(got[2*five].Tokens).To(BeNumerically("~", 200, 1e-6))
		Expect(got[0].BusySeconds).To(BeNumerically("~", 180, 1e-6))
		Expect(got[five].BusySeconds).To(BeNumerically("~", 300, 1e-6))
		var total Stats
		for _, s := range got {
			total.Merge(s)
		}
		Expect(total.Tokens).To(BeNumerically("~", 1000, 1e-6))
		// The request is counted once, where it finished.
		Expect(total.Requests).To(Equal(int64(1)))
		Expect(total.TTFT.Count()).To(Equal(uint64(1)))
		Expect(total.Rate.Count()).To(Equal(uint64(1)))
		Expect(got[2*five].Requests).To(Equal(int64(1)))
	})

	It("raises the weight of an earlier interval when late data reaches it", func() {
		at(time.Minute)
		hub.Tick("n", nil)
		at(6 * time.Minute)
		before := byStart(hub.Intervals("n", five))[0].Weight
		hub.Record("n", "m", Sample{CompletionTokens: 100, GenDuration: 5 * time.Minute})
		Expect(byStart(hub.Intervals("n", five))[0].Weight).To(BeNumerically(">", before))
	})

	It("tells a gap from an observed idle interval", func() {
		at(time.Minute)
		hub.Tick("n", nil)
		at(11 * time.Minute)
		hub.Tick("n", nil)
		got := byStart(hub.Intervals("n", five))
		Expect(got).To(HaveLen(2))
		Expect(got).NotTo(HaveKey(five))
		Expect(got[0].Observed).To(Equal(int64(1)))
		Expect(got[0].Tokens).To(BeZero())
		p := got[0].Point(start.Add(five))
		Expect(p.TokensPerSecond).To(Equal(new(0.0)))
	})

	It("gives no rate, not zero, for output without timings and still counts its tokens", func() {
		at(time.Minute)
		hub.Record("n", "m", Sample{Untimed: true, Span: 20 * time.Second, UntimedTokens: 40})
		got := byStart(hub.Intervals("n", five))[0]
		Expect(got.Tokens).To(BeNumerically("~", 40, 1e-6))
		Expect(got.BusySeconds).To(BeZero())
		p := got.Point(start.Add(five))
		Expect(p.TokensPerSecond).To(BeNil())
		Expect(p.Untimed).To(BeTrue())
		sum := got.Summary()
		Expect(sum.AverageTokensPerSecond).To(BeNil())
		Expect(sum.Tokens).To(Equal(new(40.0)))
	})

	It("summarizes averages, peaks, percentiles and energy", func() {
		for i := range 10 {
			at(time.Duration(i)*HistoryInterval + time.Second)
			hub.SetGPU("n", GPU{UtilizationPercent: new(float64(i * 10)), PowerWatts: new(360.0)})
		}
		hub.Record("n", "m", Sample{CompletionTokens: 100, GenDuration: time.Second, TTFT: 200 * time.Millisecond})
		hub.Record("n", "m", Sample{CompletionTokens: 10, GenDuration: time.Second, TTFT: 4 * time.Second})
		var total Stats
		for _, iv := range hub.Intervals("n", five) {
			total.Merge(iv.Stats)
		}
		s := total.Summary()
		Expect(s.ObservedSeconds).To(Equal(int64(300)))
		Expect(s.GPUUtilizationPercent.Average).To(BeNumerically("~", 45, 1e-9))
		Expect(s.GPUUtilizationPercent.Peak).To(Equal(90.0))
		Expect(s.PowerWatts.Average).To(Equal(360.0))
		// 360 W over ten observed intervals of 30 s.
		Expect(s.EnergyWh).To(Equal(new(30.0)))
		Expect(s.VRAMUsedPercent).To(BeNil())
		Expect(*s.RateP5TokensPerSecond).To(BeNumerically("~", 10, 1))
		Expect(*s.TTFTP50Ms).To(BeNumerically("~", 200, 20))
		Expect(*s.TTFTP95Ms).To(BeNumerically("~", 4000, 400))
		Expect(s.Requests).To(Equal(int64(2)))
	})

	It("keeps the raw peak, not the peak of the interval means", func() {
		at(time.Second)
		hub.SetGPU("n", GPU{PowerWatts: new(100.0)})
		hub.SetGPU("n", GPU{PowerWatts: new(300.0)})
		got := hub.Intervals("n", five)[0].Stats
		Expect(got.Power).To(Equal(Gauge{Sum: 200, N: 1, Max: 300}))
	})

	It("lists the machines it knows", func() {
		hub.Tick("b", nil)
		hub.Tick("a", nil)
		Expect(hub.IDs()).To(Equal([]string{"a", "b"}))
	})
})
