package hosttelemetry_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

var _ = Describe("Batch history", func() {
	var (
		now time.Time
		hub *hosttelemetry.Hub
	)
	// start is on a step boundary, so the bins of the specs are known.
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(offset time.Duration) time.Time { return start.Add(offset) }
	seen := func(id string, offsets ...time.Duration) {
		for _, o := range offsets {
			hub.TickAt(id, nil, at(o))
		}
	}
	// rate records a request that generated at tps for the 10 s before end.
	rate := func(id string, tps int, end time.Duration) {
		hub.Record(id, "m", hosttelemetry.Sample{At: at(end), CompletionTokens: tps * 10, GenDuration: 10 * time.Second, TTFT: 200 * time.Millisecond})
	}

	BeforeEach(func() {
		now = at(0)
		hub = hosttelemetry.NewWithClock(func() time.Time { return now })
	})

	It("adds the machine of a worker pool, whose readings are in another hub", func() {
		now = at(30 * time.Second)
		local := hosttelemetry.NewWithClock(func() time.Time { return now })
		seen("worker", 5*time.Second)
		rate("worker", 40, 20*time.Second)
		local.TickAt(hosttelemetry.LocalID, nil, at(5*time.Second))
		local.Record(hosttelemetry.LocalID, "m", hosttelemetry.Sample{At: at(20 * time.Second), CompletionTokens: 100, GenDuration: 10 * time.Second})

		b := hub.BatchWith([]string{"worker"}, local, hosttelemetry.LocalID, time.Hour, 90*time.Second)
		Expect(b.Nodes).To(HaveKey(hosttelemetry.LocalID))
		Expect(*b.Total.Points[0].TokensPerSecond).To(BeNumerically("~", 50, 0.01))

		// The live rate looks back ThroughputWindow only.
		now = at(20 * time.Second)
		sum := hub.Summarize([]string{"worker"}).Add(local.Summarize([]string{hosttelemetry.LocalID}))
		Expect(sum.Nodes).To(Equal(2))
		Expect(*sum.TotalTokensPerSecond).To(BeNumerically("~", 50, 0.01))
		Expect(sum.TotalPowerWatts).To(BeNil())
	})

	It("keeps the highest rate of a step, so a short generation stays visible", func() {
		now = at(3 * time.Minute)
		seen("a", 5*time.Second, 35*time.Second, 65*time.Second, 95*time.Second)
		rate("a", 40, 50*time.Second)

		b := hub.Batch([]string{"a"}, time.Hour, 90*time.Second)
		Expect(b.IntervalSeconds).To(Equal(90))
		points := b.Nodes["a"].Points
		Expect(points).To(HaveLen(2))
		Expect(*points[0].TokensPerSecond).To(BeNumerically("~", 40, 0.01))
		Expect(points[0].TS).To(Equal(at(90 * time.Second)))
		Expect(*points[1].TokensPerSecond).To(BeZero())
		// The last rate is stamped with its own interval, not the step.
		Expect(b.Nodes["a"].Last.TokensPerSecond.TS).To(Equal(at(60 * time.Second)))
		Expect(b.Nodes["a"].Last.TokensPerSecond.Value).To(BeNumerically("~", 40, 0.01))
	})

	It("does not call an interval without timings idle", func() {
		now = at(3 * time.Minute)
		seen("a", 5*time.Second, 35*time.Second, 65*time.Second)
		hub.Record("a", "m", hosttelemetry.Sample{At: at(25 * time.Second), Untimed: true, Span: 10 * time.Second})

		raw := hub.History("a", time.Hour).Points
		Expect(raw[0].Untimed).To(BeTrue())
		Expect(raw[0].TokensPerSecond).To(BeNil())
		Expect(raw[1].Untimed).To(BeFalse())
		Expect(*raw[1].TokensPerSecond).To(BeZero())

		s := hub.Batch([]string{"a"}, time.Hour, 90*time.Second).Nodes["a"]
		Expect(s.Points[0].TokensPerSecond).To(BeNil())
		Expect(s.Points[0].Untimed).To(BeTrue())
		Expect(s.Last.TokensPerSecond).To(BeNil())
	})

	It("sums machines interval by interval, not by their peaks", func() {
		now = at(3 * time.Minute)
		seen("a", 5*time.Second, 35*time.Second)
		seen("b", 5*time.Second, 35*time.Second)
		rate("a", 30, 20*time.Second)
		rate("b", 50, 50*time.Second)

		b := hub.Batch([]string{"a", "b", "unknown"}, time.Hour, 90*time.Second)
		Expect(b.Nodes).To(HaveLen(2))
		Expect(*b.Total.Points[0].TokensPerSecond).To(BeNumerically("~", 50, 0.01))
		Expect(b.Total.Last.TokensPerSecond.Value).To(BeNumerically("~", 50, 0.01))
	})

	It("averages the readings and keeps the system memory", func() {
		now = at(3 * time.Minute)
		low, high := 10.0, 30.0
		hub.SetRAMAt("a", &low, at(5*time.Second))
		hub.SetRAMAt("a", &high, at(35*time.Second))
		hub.SetRAMAt("a", nil, at(65*time.Second))

		s := hub.Batch([]string{"a"}, time.Hour, 90*time.Second).Nodes["a"]
		Expect(s.Points).To(HaveLen(1))
		Expect(*s.Points[0].RAMUsedPercent).To(BeNumerically("==", 20))
		Expect(s.Last.RAMUsedPercent.Value).To(BeNumerically("==", 30))
		Expect(s.Last.PowerWatts).To(BeNil())
	})

	It("gives the median time to first token of one model", func() {
		now = at(time.Minute)
		rate("a", 40, 50*time.Second)
		Expect(*hub.ModelTTFTP50Ms("a", "m")).To(BeNumerically("==", 200))
		Expect(hub.ModelTTFTP50Ms("a", "other")).To(BeNil())
		Expect(hub.ModelTTFTP50Ms("ghost", "m")).To(BeNil())
	})

	It("reads the step of a request", func() {
		step, err := hosttelemetry.ParseStep("")
		Expect(err).ToNot(HaveOccurred())
		Expect(step).To(Equal(90 * time.Second))
		step, err = hosttelemetry.ParseStep("40s")
		Expect(err).ToNot(HaveOccurred())
		Expect(step).To(Equal(time.Minute))
		step, err = hosttelemetry.ParseStep("48h")
		Expect(err).ToNot(HaveOccurred())
		Expect(step).To(Equal(time.Hour))
		for _, bad := range []string{"soon", "0s", "-30s"} {
			_, err = hosttelemetry.ParseStep(bad)
			Expect(err).To(HaveOccurred(), bad)
		}
	})
})
