package nodes

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

type telemetryClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *telemetryClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *telemetryClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// stuckBus never finishes a publish.
type stuckBus struct {
	*testutil.FakeBus
	release chan struct{}
}

func (b *stuckBus) Publish(string, any) error { <-b.release; return nil }

type liveMembers []cluster.LiveInstance

func (m liveMembers) ListLive(context.Context, time.Duration) ([]cluster.LiveInstance, error) {
	if m == nil {
		return nil, context.DeadlineExceeded
	}
	return m, nil
}

var _ = Describe("Node telemetry across frontends", func() {
	var (
		a, b   *NodeRegistry
		bus    *testutil.FakeBus
		clock  *telemetryClock
		db     *gorm.DB
		ctx    context.Context
		cancel context.CancelFunc
		node   *BackendNode
	)
	f := func(v float64) *float64 { return &v }

	// replica is one frontend: its own in-memory state on the shared database.
	replica := func() *NodeRegistry {
		r, err := NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		r.telemetryHub = hosttelemetry.NewWithClock(clock.now)
		return r
	}
	sample := func(tokens int) hosttelemetry.Sample {
		return hosttelemetry.Sample{At: clock.now(), CompletionTokens: tokens, GenDuration: time.Second, TTFT: 100 * time.Millisecond}
	}

	BeforeEach(func() {
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		clock = &telemetryClock{t: time.Date(2026, 12, 9, 10, 0, 1, 0, time.UTC)}
		bus = testutil.NewFakeBus()
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		a, b = replica(), replica()
		Expect(a.StartTelemetrySync(ctx, bus)).To(Succeed())
		Expect(b.StartTelemetrySync(ctx, bus)).To(Succeed())
		node = &BackendNode{Name: "w", NodeType: NodeTypeBackend, Address: "w:1"}
		Expect(a.Register(ctx, node, true)).To(Succeed())
	})

	It("merges live output from cluster members and treats a missing peer as unknown", func() {
		members := liveMembers{{Instance: cluster.Instance{ID: "a"}}, {Instance: cluster.Instance{ID: "b"}}}
		Expect(a.StartLiveSync(ctx, bus, "a", members)).To(Succeed())
		Expect(b.StartLiveSync(ctx, bus, "b", members)).To(Succeed())
		for _, r := range []*NodeRegistry{a, b} {
			for range 2 {
				r.Telemetry().StartLive(node.ID, "m").Observe(200, false)
			}
		}
		for range 10 {
			clock.add(time.Second)
			for _, batch := range []hosttelemetry.LiveBatch{a.Telemetry().LiveBatch("a"), b.Telemetry().LiveBatch("b")} {
				Expect(bus.Publish(messaging.SubjectNodeLive, batch)).To(Succeed())
			}
		}
		for _, r := range []*NodeRegistry{a, b} {
			Expect(r.Telemetry().Live(node.ID, "").OutputTPS).To(HaveValue(Equal(80.0)))
		}
		clock.add(3 * time.Second)
		Expect(a.Telemetry().Live(node.ID, "").OutputTPS).To(BeNil())
	})
	It("publishes an idle heartbeat and fails closed if membership is unavailable", func() {
		Expect(a.StartLiveSync(ctx, bus, "a", liveMembers(nil))).To(Succeed())
		clock.add(11 * time.Second)
		Eventually(func() int { return bus.PublishCount(messaging.SubjectNodeLive) }, 3*time.Second).Should(BeNumerically(">=", 1))
		Expect(a.Telemetry().Live(node.ID, "").Coverage).To(Equal("partial"))
	})
	It("shows a heartbeat of one frontend on the other", func() {
		total, free := uint64(1000), uint64(250)
		Expect(a.Heartbeat(ctx, node.ID, &HeartbeatUpdate{
			PowerWatts: f(120), GPUUtilizationPercent: f(40), GPUTemperatureC: f(50),
			TotalVRAM: &total, AvailableVRAM: &free,
		})).To(Succeed())

		Eventually(func() *hosttelemetry.Telemetry { return b.Telemetry().Telemetry(node.ID) }).ShouldNot(BeNil())
		Expect(b.Telemetry().Telemetry(node.ID)).To(Equal(a.Telemetry().Telemetry(node.ID)))

		extras, err := b.GetWithExtras(ctx, node.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(extras.LoadHistory).To(Equal([]float64{75}))

		clock.add(hosttelemetry.HistoryInterval)
		Expect(b.Telemetry().History(node.ID, time.Hour)).To(Equal(a.Telemetry().History(node.ID, time.Hour)))
		Expect(b.Telemetry().History(node.ID, time.Hour).Points).To(HaveLen(1))
	})

	It("counts a request once on every frontend", func() {
		a.RecordInference(node.ID, "llama", sample(30))
		Eventually(func() *hosttelemetry.Telemetry { return b.Telemetry().Telemetry(node.ID) }).ShouldNot(BeNil())
		// FakeBus gives A its own message back; a second flush interval would
		// also show a re-publish by B.
		Consistently(func() int { return bus.PublishCount(messaging.SubjectNodeTelemetry) }, 2*telemetryFlushInterval).Should(Equal(1))

		for _, r := range []*NodeRegistry{a, b} {
			Expect(*r.Telemetry().Telemetry(node.ID).TokensPerSecond).To(BeNumerically("~", 30, 0.01))
			Expect(*r.Telemetry().Telemetry(node.ID).TTFTP50Ms).To(BeNumerically("~", 100, 0.01))
			Expect(*r.Telemetry().ModelTokensPerSecond(node.ID, "llama")).To(BeNumerically("~", 30, 0.01))
		}
		clock.add(hosttelemetry.HistoryInterval)
		for _, r := range []*NodeRegistry{a, b} {
			points := r.Telemetry().History(node.ID, time.Hour).Points
			Expect(points).To(HaveLen(1))
			Expect(*points[0].TokensPerSecond).To(BeNumerically("~", 30, 0.01))
		}
	})

	It("adds up the requests that both frontends served", func() {
		a.RecordInference(node.ID, "llama", sample(30))
		b.RecordInference(node.ID, "llama", sample(20))
		for _, r := range []*NodeRegistry{a, b} {
			Eventually(func() float64 {
				if t := r.Telemetry().Telemetry(node.ID); t != nil && t.TokensPerSecond != nil {
					return *t.TokensPerSecond
				}
				return 0
			}).Should(BeNumerically("~", 50, 0.01))
		}
	})

	It("has the same idle zeros and long generation in the history of both", func() {
		for range 3 {
			Expect(a.Heartbeat(ctx, node.ID, &HeartbeatUpdate{})).To(Succeed())
			Eventually(func() int { return bus.PublishCount(messaging.SubjectNodeTelemetry) }).Should(BeNumerically(">", 0))
			// Let the beat reach B before the clock moves.
			time.Sleep(2 * telemetryFlushInterval)
			clock.add(hosttelemetry.HistoryInterval)
		}
		// B served a request that generated over the last two intervals.
		s := sample(600)
		s.GenDuration = time.Minute
		b.RecordInference(node.ID, "llama", s)
		time.Sleep(2 * telemetryFlushInterval)

		for _, r := range []*NodeRegistry{a, b} {
			points := r.Telemetry().History(node.ID, time.Hour).Points
			Expect(points).To(HaveLen(3))
			var rates []float64
			for _, p := range points {
				Expect(p.TokensPerSecond).ToNot(BeNil())
				rates = append(rates, *p.TokensPerSecond)
			}
			Expect(rates[0]).To(BeZero())
			Expect(rates[1:]).To(HaveEach(BeNumerically("~", 10, 0.1)))
		}
	})

	It("drops a removed node on every frontend", func() {
		Expect(a.Heartbeat(ctx, node.ID, &HeartbeatUpdate{PowerWatts: f(10)})).To(Succeed())
		Eventually(func() *hosttelemetry.Telemetry { return b.Telemetry().Telemetry(node.ID) }).ShouldNot(BeNil())
		Expect(a.Deregister(ctx, node.ID)).To(Succeed())
		Eventually(func() *hosttelemetry.Telemetry { return b.Telemetry().Telemetry(node.ID) }).Should(BeNil())
	})

	It("keeps messages small", func() {
		var mu sync.Mutex
		var sizes []int
		_, err := messaging.SubscribeJSON(bus, messaging.SubjectNodeTelemetry, func(ev messaging.NodeTelemetryEvent) {
			mu.Lock()
			defer mu.Unlock()
			sizes = append(sizes, len(ev.Items))
		})
		Expect(err).ToNot(HaveOccurred())
		for range 3 * telemetryBatch {
			a.RecordInference(node.ID, "llama", sample(1))
		}
		Eventually(func() int {
			mu.Lock()
			defer mu.Unlock()
			n := 0
			for _, s := range sizes {
				Expect(s).To(BeNumerically("<=", telemetryBatch))
				n += s
			}
			return n
		}).Should(Equal(3 * telemetryBatch))
	})

	It("never blocks a request on a bus that is stuck", func() {
		stuck := &stuckBus{FakeBus: testutil.NewFakeBus(), release: make(chan struct{})}
		DeferCleanup(func() { close(stuck.release) })
		r := replica()
		Expect(r.StartTelemetrySync(ctx, stuck)).To(Succeed())
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 3 * telemetryQueue {
				r.RecordInference(node.ID, "llama", sample(1))
			}
		}()
		Eventually(done, 10*time.Second).Should(BeClosed())
	})

	It("keeps the telemetry local without a bus", func() {
		r := replica()
		Expect(r.StartTelemetrySync(ctx, nil)).To(Succeed())
		r.RecordInference(node.ID, "llama", sample(5))
		Expect(r.Telemetry().Telemetry(node.ID)).ToNot(BeNil())
	})
})
