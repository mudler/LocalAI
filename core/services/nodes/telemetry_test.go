package nodes

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// recordingTracker is an in-flight tracker that also takes the measurements.
type recordingTracker struct {
	fakeInFlightTracker
	mu      sync.Mutex
	samples []hosttelemetry.Sample
	models  []string
}

func (r *recordingTracker) RecordInference(_, model string, s hosttelemetry.Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, s)
	r.models = append(r.models, model)
}

var _ = Describe("Request measurement of the in-flight tracker", func() {
	It("records the timings of a streamed request", func() {
		tracker := &recordingTracker{}
		backend := &fakeGRPCBackend{streamReplies: []*pb.Reply{
			{Message: []byte("a")},
			{Message: []byte("b"), Tokens: 20, PromptTokens: 100, TimingTokenGeneration: 1000, TimingPromptProcessing: 200},
		}}
		client := NewInFlightTrackingClient(backend, tracker, "n1", "llama", 0)

		err := client.PredictStream(context.Background(), &pb.PredictOptions{}, func(*pb.Reply) {})
		Expect(err).ToNot(HaveOccurred())

		Expect(tracker.samples).To(HaveLen(1))
		Expect(tracker.models).To(Equal([]string{"llama"}))
		Expect(tracker.samples[0].CompletionTokens).To(Equal(20))
		Expect(tracker.samples[0].GenDuration).To(Equal(time.Second))
		Expect(tracker.samples[0].TTFT).To(BeNumerically(">=", 0))
	})

	It("records a request that is not streamed", func() {
		tracker := &recordingTracker{}
		backend := &fakeGRPCBackend{predictReply: &pb.Reply{Message: []byte("x"), Tokens: 10, TimingTokenGeneration: 500, TimingPromptProcessing: 50}}
		client := NewInFlightTrackingClient(backend, tracker, "n1", "llama", 0)
		_, err := client.Predict(context.Background(), &pb.PredictOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(tracker.samples).To(HaveLen(1))
		Expect(tracker.samples[0].TTFT).To(Equal(50 * time.Millisecond))
	})

	It("records nothing when the request fails", func() {
		tracker := &recordingTracker{}
		backend := &fakeGRPCBackend{predictErr: context.DeadlineExceeded, predictReply: &pb.Reply{Tokens: 5, TimingTokenGeneration: 100}}
		client := NewInFlightTrackingClient(backend, tracker, "n1", "llama", 0)
		_, err := client.Predict(context.Background(), &pb.PredictOptions{})
		Expect(err).To(HaveOccurred())
		Expect(tracker.samples).To(BeEmpty())
	})

	It("marks a reply with no timing as untimed and rates nothing", func() {
		tracker := &recordingTracker{}
		backend := &fakeGRPCBackend{predictReply: &pb.Reply{Message: []byte("hello")}}
		client := NewInFlightTrackingClient(backend, tracker, "n1", "llama", 0)
		_, err := client.Predict(context.Background(), &pb.PredictOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(tracker.samples).To(HaveLen(1))
		Expect(tracker.samples[0].Untimed).To(BeTrue())
		Expect(tracker.samples[0].GenDuration).To(BeZero())
		Expect(tracker.samples[0].TTFT).To(BeZero())
	})

	It("still works with a tracker that cannot record", func() {
		backend := &fakeGRPCBackend{predictReply: &pb.Reply{Tokens: 5, TimingTokenGeneration: 100}}
		client := NewInFlightTrackingClient(backend, &fakeInFlightTracker{}, "n1", "llama", 0)
		_, err := client.Predict(context.Background(), &pb.PredictOptions{})
		Expect(err).ToNot(HaveOccurred())
	})
})

var _ = Describe("NodeRegistry telemetry", func() {
	var (
		registry *NodeRegistry
		db       *gorm.DB
		ctx      = context.Background()
	)
	f := func(v float64) *float64 { return &v }

	BeforeEach(func() {
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		registry, err = NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	register := func(name string) *BackendNode {
		n := &BackendNode{Name: name, NodeType: NodeTypeBackend, Address: name + ":1"}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		return n
	}
	extras := func(id string) NodeWithExtras {
		n, err := registry.GetWithExtras(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		return *n
	}

	It("keeps a plain heartbeat out of storage and reports live coverage separately", func() {
		n := register("plain")
		before, err := registry.Get(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())

		Expect(registry.Heartbeat(ctx, n.ID, nil)).To(Succeed())
		Expect(registry.Heartbeat(ctx, n.ID, &HeartbeatUpdate{})).To(Succeed())

		after, err := registry.Get(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		after.LastHeartbeat, after.UpdatedAt = before.LastHeartbeat, before.UpdatedAt
		Expect(*after).To(Equal(*before))

		ex := extras(n.ID)
		Expect(ex.Telemetry.Live.Coverage).To(Equal("warming"))
		raw, err := json.Marshal(ex)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).ToNot(ContainSubstring("tokens_per_second"))
	})

	It("shows the GPU reading of a heartbeat and keeps it out of the database", func() {
		n := register("gpu")
		Expect(registry.Heartbeat(ctx, n.ID, &HeartbeatUpdate{
			GPUUtilizationPercent: f(42), PowerWatts: f(180.5), GPUTemperatureC: f(66),
		})).To(Succeed())

		tel := extras(n.ID).Telemetry
		Expect(tel).ToNot(BeNil())
		Expect(*tel.GPUUtilizationPercent).To(Equal(42.0))
		Expect(*tel.PowerWatts).To(Equal(180.5))
		Expect(*tel.GPUTemperatureC).To(Equal(66.0))
		Expect(tel.TokensPerSecond).To(BeNil())

		list, err := registry.ListWithExtras(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Telemetry).ToNot(BeNil())

		// A later beat without telemetry keeps the reading for its lifetime.
		Expect(registry.Heartbeat(ctx, n.ID, &HeartbeatUpdate{CPUUsagePercent: f(3)})).To(Succeed())
		Expect(extras(n.ID).Telemetry.PowerWatts).ToNot(BeNil())
	})

	It("counts the machine of a worker pool in the totals, once asked to", func() {
		worker := register("a")
		Expect(registry.Heartbeat(ctx, worker.ID, &HeartbeatUpdate{PowerWatts: f(100)})).To(Succeed())
		local := hosttelemetry.New()
		local.SetGPU(hosttelemetry.LocalID, hosttelemetry.GPU{PowerWatts: f(50)})

		sum, err := registry.TelemetrySummary(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(sum.Nodes).To(Equal(1))

		registry.CountThisMachine(local)
		sum, err = registry.TelemetrySummary(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(sum.Nodes).To(Equal(2))
		Expect(*sum.TotalPowerWatts).To(Equal(150.0))
	})

	It("adds a history point on a heartbeat and sums the cluster", func() {
		clock := &telemetryClock{t: time.Now().Truncate(hosttelemetry.HistoryInterval)}
		registry.telemetryHub = hosttelemetry.NewWithClock(clock.now)
		a, b := register("a"), register("b")
		Expect(registry.Heartbeat(ctx, a.ID, &HeartbeatUpdate{PowerWatts: f(100)})).To(Succeed())
		Expect(registry.Heartbeat(ctx, b.ID, &HeartbeatUpdate{PowerWatts: f(50)})).To(Succeed())
		clock.add(2 * time.Second)
		registry.RecordInference(a.ID, "m", hosttelemetry.Sample{At: clock.now(), CompletionTokens: 30, GenDuration: time.Second})

		sum, err := registry.TelemetrySummary(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(*sum.TotalPowerWatts).To(Equal(150.0))
		Expect(*sum.TotalTokensPerSecond).To(BeNumerically("~", 30, 0.5))
		Expect(sum.PowerReportingNodes).To(Equal(2))
		Expect(sum.Nodes).To(Equal(2))

		clock.add(hosttelemetry.HistoryInterval)
		Expect(registry.Telemetry().History(a.ID, time.Hour).Points).To(HaveLen(1))
	})

	It("keeps nothing for a heartbeat of an unknown node", func() {
		Expect(registry.Heartbeat(ctx, "ghost", &HeartbeatUpdate{PowerWatts: f(1)})).ToNot(Succeed())
		Expect(registry.Telemetry().Telemetry("ghost")).To(BeNil())
		Expect(registry.Telemetry().History("ghost", time.Hour).Points).To(BeEmpty())
	})

	It("reports active streaming rates on node and model rows before completion", func() {
		c := &telemetryClock{t: time.Now().Truncate(time.Second)}
		registry.telemetryHub = hosttelemetry.NewWithClock(c.now)
		n := register("active")
		Expect(db.Create(&NodeModel{ID: "r", NodeID: n.ID, ModelName: "a", State: "loaded"}).Error).To(Succeed())
		registry.Telemetry().StartLive(n.ID, "a").Observe(100, false)
		registry.Telemetry().StartLive(n.ID, "b").Observe(200, false)
		c.add(10 * time.Second)
		models, err := registry.GetNodeModels(ctx, n.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(models).To(HaveLen(1))
		Expect(models[0].Live.OutputTPS).To(HaveValue(Equal(10.0)))
		Expect(extras(n.ID).Telemetry.Live.OutputTPS).To(HaveValue(Equal(30.0)))
		Expect(extras(n.ID).Telemetry.TokensPerSecond).To(BeNil())
	})
	It("puts the generation rate on the loaded models of a node", func() {
		n := register("models")
		Expect(db.Create(&NodeModel{ID: "r1", NodeID: n.ID, ModelName: "llama", State: "loaded"}).Error).To(Succeed())
		Expect(db.Create(&NodeModel{ID: "r2", NodeID: n.ID, ModelName: "idle", State: "loaded"}).Error).To(Succeed())
		registry.RecordInference(n.ID, "llama", hosttelemetry.Sample{At: time.Now(), CompletionTokens: 50, GenDuration: time.Second})

		models, err := registry.GetNodeModels(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		rates := map[string]*float64{}
		for _, m := range models {
			rates[m.ModelName] = m.TokensPerSecond
		}
		Expect(*rates["llama"]).To(BeNumerically("~", 50, 0.5))
		Expect(rates["idle"]).To(BeNil())

		raw, err := json.Marshal(models)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"tokens_per_second"`))
		Expect(string(raw)).To(ContainSubstring(`"in_flight"`))
	})

	It("drops the telemetry and history when the node is removed", func() {
		clock := &telemetryClock{t: time.Now()}
		registry.telemetryHub = hosttelemetry.NewWithClock(clock.now)
		n := register("gone")
		Expect(registry.Heartbeat(ctx, n.ID, &HeartbeatUpdate{PowerWatts: f(10)})).To(Succeed())
		clock.add(hosttelemetry.HistoryInterval)
		Expect(registry.Telemetry().History(n.ID, time.Hour).Points).To(HaveLen(1))
		Expect(registry.Deregister(ctx, n.ID)).To(Succeed())
		Expect(registry.Telemetry().Telemetry(n.ID)).To(BeNil())
		Expect(registry.Telemetry().History(n.ID, time.Hour).Points).To(BeEmpty())
	})
})

var _ = Describe("Memory history of the heartbeats", func() {
	It("keeps the used share of the system memory, with the total of the registration", func() {
		ctx := context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "ram.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		registry, err := NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		now := time.Now()
		registry.telemetryHub = hosttelemetry.NewWithClock(func() time.Time { return now })

		node := &BackendNode{Name: "w1", NodeType: NodeTypeBackend, Address: "w1:1", TotalRAM: 1000}
		Expect(registry.Register(ctx, node, true)).To(Succeed())
		free := uint64(250)
		Expect(registry.Heartbeat(ctx, node.ID, &HeartbeatUpdate{AvailableRAM: &free})).To(Succeed())
		// The point of an interval exists once it has ended.
		now = now.Add(hosttelemetry.HistoryInterval)
		points := registry.Telemetry().History(node.ID, time.Hour).Points
		Expect(points).To(HaveLen(1))
		Expect(*points[0].RAMUsedPercent).To(Equal(75.0))

		// A worker that registers again may have another total.
		Expect(registry.Register(ctx, &BackendNode{Name: "w1", NodeType: NodeTypeBackend, Address: "w1:1", TotalRAM: 500}, true)).To(Succeed())
		Expect(registry.Heartbeat(ctx, node.ID, &HeartbeatUpdate{AvailableRAM: &free})).To(Succeed())
		now = now.Add(hosttelemetry.HistoryInterval)
		points = registry.Telemetry().History(node.ID, time.Hour).Points
		Expect(*points[len(points)-1].RAMUsedPercent).To(Equal(50.0))
	})
})
