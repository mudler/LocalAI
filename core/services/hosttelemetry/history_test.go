package hosttelemetry

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

func TestHostTelemetrySpecs(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "HostTelemetry suite")
}

var _ = Describe("History", func() {
	var (
		h *Hub
		c *clock
	)
	points := func() []Point { return h.History("n", time.Hour).Points }

	BeforeEach(func() { h, c = newHub() })

	It("has one point for each ended interval, with the average of its readings", func() {
		h.SetGPU("n", GPU{PowerWatts: f(100)})
		h.Tick("n", f(10))
		c.add(10 * time.Second)
		h.Tick("n", f(11))
		c.add(10 * time.Second)
		h.Tick("n", f(12))
		// The interval that is still running has no point.
		Expect(points()).To(BeEmpty())

		c.add(10 * time.Second)
		Expect(points()).To(HaveLen(1))
		Expect(*points()[0].VRAMUsedPercent).To(Equal(11.0))
		Expect(points()[0].TS).To(BeTemporally("==", c.now()))
	})

	It("keeps at most one hour, oldest first", func() {
		for range 300 {
			h.SetGPU("n", GPU{PowerWatts: f(100)})
			h.Tick("n", nil)
			c.add(HistoryInterval)
		}
		got := h.History("n", 24*time.Hour)
		Expect(got.IntervalSeconds).To(Equal(30))
		Expect(got.Points).To(HaveLen(120))
		for i := 1; i < len(got.Points); i++ {
			Expect(got.Points[i].TS).To(BeTemporally(">", got.Points[i-1].TS))
		}
		last := got.Points[len(got.Points)-1]
		Expect(*last.PowerWatts).To(Equal(100.0))
		Expect(last.VRAMUsedPercent).To(BeNil())
		Expect(len(h.History("n", 5*time.Minute).Points)).To(BeNumerically("~", 10, 1))
	})

	It("rates the whole interval, so a short request is not lost", func() {
		// Both are long out of the 10 s window of the live rate, or the
		// first one is, when the interval ends.
		c.add(2 * time.Second)
		h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 40, GenDuration: time.Second})
		h.Tick("n", nil)
		c.add(10 * time.Second)
		h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 60, GenDuration: time.Second})
		c.add(18 * time.Second)

		Expect(points()).To(HaveLen(1))
		// 100 tokens in 2 busy seconds.
		Expect(*points()[0].TokensPerSecond).To(BeNumerically("~", 50, 0.01))
	})

	It("counts the time that two requests overlap once", func() {
		c.add(10 * time.Second)
		for range 2 {
			h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 20, GenDuration: 2 * time.Second})
		}
		c.add(20 * time.Second)
		Expect(*points()[0].TokensPerSecond).To(BeNumerically("~", 20, 0.01))
	})

	It("adds a long request to every interval it generated in", func() {
		h.Tick("n", nil)
		c.add(30 * time.Second)
		h.Tick("n", nil)
		c.add(30 * time.Second)
		// It is known only now, after both intervals ended.
		h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 600, GenDuration: time.Minute})

		Expect(points()).To(HaveLen(2))
		for _, p := range points() {
			Expect(*p.TokensPerSecond).To(BeNumerically("~", 10, 0.01))
		}
	})

	It("is the same whatever order the observations arrive in", func() {
		other := NewWithClock(c.now)
		t0 := c.now()
		c.add(10 * time.Second)
		t1 := c.now()
		c.add(25 * time.Second)
		s := Sample{At: t1, CompletionTokens: 30, GenDuration: time.Second}
		h.SetGPUAt("n", GPU{PowerWatts: f(100)}, t0)
		h.SetGPUAt("n", GPU{PowerWatts: f(200)}, t1)
		h.Record("n", "m", s)
		other.Record("n", "m", s)
		other.SetGPUAt("n", GPU{PowerWatts: f(200)}, t1)
		other.SetGPUAt("n", GPU{PowerWatts: f(100)}, t0)

		Expect(other.History("n", time.Hour).Points).To(Equal(points()))
		Expect(*points()[0].PowerWatts).To(Equal(150.0))
		// A reading that arrives late does not replace a newer one.
		Expect(*other.Telemetry("n").PowerWatts).To(Equal(200.0))
	})

	It("reads zero for an observed idle interval and null for an unobserved one", func() {
		h.Tick("n", nil)
		c.add(HistoryInterval)
		// The machine is not seen for one interval: offline.
		c.add(HistoryInterval)
		h.SetGPU("n", GPU{PowerWatts: f(10)})
		c.add(HistoryInterval)

		got := points()
		Expect(got).To(HaveLen(2))
		for _, p := range got {
			Expect(p.TokensPerSecond).To(HaveValue(BeZero()))
		}
		Expect(got[1].TS.Sub(got[0].TS)).To(Equal(2 * HistoryInterval))
		// No fake zero in the live reading.
		Expect(h.Telemetry("n").TokensPerSecond).To(BeNil())
		Expect(h.ModelTokensPerSecond("n", "m")).To(BeNil())
	})

	It("reads null, not zero, while a backend with no timing served", func() {
		for range 3 {
			h.Tick("n", nil)
			c.add(HistoryInterval)
		}
		h.Record("n", "m", Sample{At: c.now().Add(-time.Second), Untimed: true, Span: 40 * time.Second})

		got := points()
		Expect(got).To(HaveLen(3))
		Expect(got[0].TokensPerSecond).To(HaveValue(BeZero()))
		Expect(got[1].TokensPerSecond).To(BeNil())
		Expect(got[2].TokensPerSecond).To(BeNil())
		Expect(h.Telemetry("n")).To(BeNil())
	})

	It("shows a long generation in every interval it covered, once it finishes", func() {
		for range 3 {
			h.Tick("n", nil)
			c.add(HistoryInterval)
		}
		Expect(points()).To(HaveEach(HaveField("TokensPerSecond", HaveValue(BeZero()))))

		h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 600, GenDuration: time.Minute})
		got := points()
		Expect(got[0].TokensPerSecond).To(HaveValue(BeZero()))
		Expect(got[1].TokensPerSecond).To(HaveValue(BeNumerically("~", 10, 0.01)))
		Expect(got[2].TokensPerSecond).To(HaveValue(BeNumerically("~", 10, 0.01)))
	})
})

var _ = Describe("Observer", func() {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	It("gives nothing for a request with neither output nor timing", func() {
		o := NewObserver(start)
		o.Reply(nil, false, start)
		_, ok := o.Finish(start.Add(time.Second))
		Expect(ok).To(BeFalse())
		_, ok = o.Abandon(start.Add(time.Second))
		Expect(ok).To(BeFalse())
	})

	It("marks output with no timing as untimed", func() {
		o := NewObserver(start)
		o.Reply(&pb.Reply{Message: []byte("x")}, false, start)
		s, ok := o.Finish(start.Add(time.Second))
		Expect(ok).To(BeTrue())
		Expect(s).To(Equal(Sample{At: start.Add(time.Second), Untimed: true, Span: time.Second}))
	})

	It("rates nothing of a cancelled stream but keeps the time it ran", func() {
		o := NewObserver(start)
		o.Reply(&pb.Reply{Message: []byte("a"), Tokens: 50, TimingTokenGeneration: 1000}, true, start.Add(time.Second))
		s, ok := o.Abandon(start.Add(time.Minute))
		Expect(ok).To(BeTrue())
		Expect(s).To(Equal(Sample{At: start.Add(time.Minute), Untimed: true, Span: time.Minute}))
	})
})
