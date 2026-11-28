package nodes

import (
	"context"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// When every node a model may use hosts a model it shares a concurrency group
// with, the scheduler evicts the conflict, as single-node mode does, instead
// of loading beside it (#13366).
var _ = Describe("Concurrency-group eviction in distributed mode", func() {
	const (
		gib   = uint64(1) << 30
		model = "big"
	)
	var (
		ctx      context.Context
		db       *gorm.DB
		registry *NodeRegistry
		unloader *fakeUnloader
		pinned   *fakePinnedResolver
		policy   MemoryPolicy
		estimate uint64
	)

	BeforeEach(func() {
		if runtime.GOOS == "darwin" {
			Skip("testcontainers requires Docker, not available on macOS CI")
		}
		ctx = context.Background()
		db = testutil.SetupTestDB()
		var err error
		registry, err = NewNodeRegistry(db)
		Expect(err).NotTo(HaveOccurred())
		blob, err := proto.Marshal(&pb.ModelOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(registry.UpsertModelLoadInfo(ctx, model, "llama-cpp", blob)).To(Succeed())
		unloader = &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "127.0.0.1:9001"}}
		pinned = &fakePinnedResolver{}
		policy = DefaultMemoryPolicy()
		policy.LRUMaxRetries = 1
		policy.LRURetryInterval = 10 * time.Millisecond
		registry.SetMemoryPolicy(func() MemoryPolicy { return policy })
		estimate = 0
	})

	newRouter := func() *SmartRouter {
		backend := &stubBackend{healthResult: true, loadResult: &pb.Result{Success: true}}
		r := NewSmartRouter(registry, SmartRouterOptions{
			Unloader: unloader, ClientFactory: &stubClientFactory{client: backend}, DB: db,
			ConflictResolver: &fakeConflictResolver{conflicts: map[string][]string{model: {"rival"}}},
			PinnedResolver:   pinned,
		})
		r.vramEstimator = func(context.Context, *pb.ModelOptions) uint64 { return estimate }
		return r
	}

	schedule := func() *BackendNode {
		node, err := newRouter().ScheduleAndLoadModel(ctx, model, nil)
		Expect(err).NotTo(HaveOccurred())
		return node
	}

	registerVRAM := func(name string, total, available uint64) *BackendNode {
		node := &BackendNode{Name: name, NodeType: NodeTypeBackend, Address: name + ":50051", TotalVRAM: total, AvailableVRAM: available}
		Expect(registry.Register(ctx, node, true)).To(Succeed())
		fetched, err := registry.GetByName(ctx, name)
		Expect(err).NotTo(HaveOccurred())
		Expect(registry.SetNodeLabel(ctx, fetched.ID, "gpu", name)).To(Succeed())
		Expect(registry.SetNodeLabel(ctx, fetched.ID, "pool", "shared")).To(Succeed())
		return fetched
	}
	register := func(name string) *BackendNode { return registerVRAM(name, 0, 0) }

	loaded := func(node *BackendNode, name string, age time.Duration) {
		Expect(registry.SetNodeModel(ctx, node.ID, name, 0, "loaded", "", 0)).To(Succeed())
		Expect(db.Model(&NodeModel{}).Where("node_id = ? AND model_name = ?", node.ID, name).
			Update("last_used", time.Now().Add(-age)).Error).To(Succeed())
	}

	replicasOf := func(name string) int64 {
		var n int64
		Expect(db.Model(&NodeModel{}).Where("model_name = ?", name).Count(&n).Error).To(Succeed())
		return n
	}

	// allow pins the model to one node, or to the shared pool of all nodes.
	allow := func(nodes ...*BackendNode) {
		selector := `{"gpu":"` + nodes[0].Name + `"}`
		if len(nodes) > 1 {
			selector = `{"pool":"shared"}`
		}
		Expect(registry.SetModelScheduling(ctx, &ModelSchedulingConfig{ModelName: model, NodeSelector: selector})).To(Succeed())
	}

	It("evicts only the conflicting model when every allowed node hosts one", func() {
		gpu := register("gpu-a")
		loaded(gpu, "other", 2*time.Hour) // older, but not in the group
		loaded(gpu, "rival", time.Hour)
		allow(gpu)

		Expect(schedule().ID).To(Equal(gpu.ID))
		Expect(replicasOf("rival")).To(BeZero())
		Expect(replicasOf("other")).To(BeNumerically("==", 1))
	})

	It("counts the conflict first when it evicts for memory", func() {
		// 9 GiB used by two replicas (4.5 GiB each in the plan), 1 GiB free,
		// 4 GiB needed: one eviction is enough, and it is the conflict.
		estimate = 4 * gib
		gpu := registerVRAM("gpu-a", 10*gib, 1*gib)
		loaded(gpu, "other", 2*time.Hour)
		loaded(gpu, "rival", time.Hour)
		allow(gpu)

		Expect(schedule().ID).To(Equal(gpu.ID))
		Expect(replicasOf("rival")).To(BeZero())
		Expect(replicasOf("other")).To(BeNumerically("==", 1))
	})

	It("prefers a node without a conflict and evicts nothing", func() {
		busy := register("gpu-a")
		free := register("gpu-b")
		loaded(busy, "rival", time.Hour)
		allow(busy, free)

		Expect(schedule().ID).To(Equal(free.ID))
		Expect(replicasOf("rival")).To(BeNumerically("==", 1))
	})

	It("never evicts a conflict that is serving a request, and still loads", func() {
		gpu := register("gpu-a")
		loaded(gpu, "rival", time.Hour)
		Expect(registry.IncrementInFlight(ctx, gpu.ID, "rival", 0)).To(Succeed())
		allow(gpu)

		Expect(schedule().ID).To(Equal(gpu.ID))
		Expect(replicasOf("rival")).To(BeNumerically("==", 1))
	})

	It("never evicts a pinned conflict", func() {
		gpu := register("gpu-a")
		loaded(gpu, "rival", time.Hour)
		pinned.names = []string{"rival"}
		allow(gpu)

		Expect(schedule().ID).To(Equal(gpu.ID))
		Expect(replicasOf("rival")).To(BeNumerically("==", 1))
	})

	It("refuses with a retryable error and evicts nothing when model swap is off", func() {
		policy.ModelSwap = false
		gpu := register("gpu-a")
		loaded(gpu, "rival", time.Hour)
		allow(gpu)

		_, err := newRouter().ScheduleAndLoadModel(ctx, model, nil)

		Expect(err).To(MatchError(ErrModelSwapDisabled))
		Expect(err).To(MatchError(ErrNoAvailableNodes))
		Expect(replicasOf("rival")).To(BeNumerically("==", 1))
		Expect(replicasOf(model)).To(BeZero())
	})
})
