package nodes

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// An estimate read from a local weight file is advisory: it can be too high,
// so it never refuses a load. With distributed_memory_eviction allowed for a
// node (by the node, else by the cluster), the scheduler unloads idle models
// there to make room, as single-node mode does (#13366). These specs use the
// pure-Go SQLite registry, so they need no container.
var _ = Describe("Eviction for an advisory size estimate", func() {
	const (
		gib   = uint64(1) << 30
		model = "big"
	)
	var (
		ctx       context.Context
		db        *gorm.DB
		registry  *NodeRegistry
		unloader  *fakeUnloader
		pinned    *fakePinnedResolver
		conflicts map[string][]string
		policy    MemoryPolicy
		estimate  uint64
		nodeA     *BackendNode
		nodeB     *BackendNode
	)

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		registry, err = NewNodeRegistry(db)
		Expect(err).NotTo(HaveOccurred())

		// A local weight file makes the estimate advisory.
		path := filepath.Join(GinkgoT().TempDir(), "model.gguf")
		Expect(os.WriteFile(path, []byte("weights"), 0o600)).To(Succeed())
		blob, err := proto.Marshal(&pb.ModelOptions{ModelFile: path})
		Expect(err).NotTo(HaveOccurred())
		Expect(registry.UpsertModelLoadInfo(ctx, model, "llama-cpp", blob)).To(Succeed())

		unloader = &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "127.0.0.1:9001"}}
		pinned = &fakePinnedResolver{}
		conflicts = map[string][]string{}
		policy = DefaultMemoryPolicy()
		policy.LRUMaxRetries = 1
		policy.LRURetryInterval = 10 * time.Millisecond
		registry.SetMemoryPolicy(func() MemoryPolicy { return policy })
		// node-a: 48 GiB, two idle models use 40 GiB (20 GiB each in the
		// plan), 8 GiB free. node-b: empty, but 24 GiB can never hold 25 GiB.
		estimate = 25 * gib
		nodeA = registerNode(ctx, registry, "node-a", 48*gib, 8*gib, NodeLimits{})
		nodeB = registerNode(ctx, registry, "node-b", 24*gib, 24*gib, NodeLimits{})
		loadedAt(ctx, db, registry, nodeA, "old", 2*time.Hour)
		loadedAt(ctx, db, registry, nodeA, "recent", time.Hour)
	})

	newRouter := func() *SmartRouter {
		backend := &stubBackend{healthResult: true, loadResult: &pb.Result{Success: true}}
		r := NewSmartRouter(registry, SmartRouterOptions{
			Unloader: unloader, ClientFactory: &stubClientFactory{client: backend}, DB: db,
			ConflictResolver: &fakeConflictResolver{conflicts: conflicts},
			PinnedResolver:   pinned,
		})
		r.vramEstimator = func(context.Context, *pb.ModelOptions) uint64 { return estimate }
		return r
	}

	schedule := func() *BackendNode {
		node, err := newRouter().ScheduleAndLoadModel(ctx, model, nil)
		Expect(err).NotTo(HaveOccurred(), "an advisory estimate never refuses a load")
		return node
	}

	replicasOf := func(name string) int64 {
		var n int64
		Expect(db.Model(&NodeModel{}).Where("model_name = ?", name).Count(&n).Error).To(Succeed())
		return n
	}

	pinTo := func(n *BackendNode) {
		Expect(registry.SetNodeLabel(ctx, n.ID, "gpu", n.Name)).To(Succeed())
		Expect(registry.SetModelScheduling(ctx, &ModelSchedulingConfig{ModelName: model, NodeSelector: `{"gpu":"` + n.Name + `"}`})).To(Succeed())
	}

	workerLimits := func(mode string) NodeLimits {
		l := NodeLimits{}
		if mode != "" {
			l.DistributedMemoryEviction = &mode
		}
		return l
	}
	// setWorker stores the value the worker of n reported at registration.
	// A real re-registration also clears the node's replicas (the worker
	// restarted), so the matrix sets the column directly.
	setWorker := func(n *BackendNode, mode string) {
		var row BackendNode
		row.SetWorkerLimits(workerLimits(mode))
		Expect(db.Model(&BackendNode{}).Where("id = ?", n.ID).Update(ColLimitsWorker, row.LimitsWorker).Error).To(Succeed())
	}
	// reregister registers the worker of n again, as after a restart, and
	// loads its models again.
	reregister := func(n *BackendNode, mode string) {
		registerNode(ctx, registry, n.Name, n.TotalVRAM, n.AvailableVRAM, workerLimits(mode))
		loadedAt(ctx, db, registry, n, "old", 2*time.Hour)
		loadedAt(ctx, db, registry, n, "recent", time.Hour)
	}

	It("by default neither evicts nor refuses: the old placement applies", func() {
		Expect(schedule().ID).To(Equal(nodeB.ID))
		Expect(unloader.unloadCalls).To(BeEmpty())
		Expect(replicasOf("old") + replicasOf("recent")).To(BeNumerically("==", 2))
	})

	DescribeTable("resolves the node value first, then the cluster switch",
		func(global bool, nodeMode string, evicts bool) {
			policy.DistributedMemoryEviction = global
			setWorker(nodeA, nodeMode)

			node := schedule()

			if evicts {
				Expect(node.ID).To(Equal(nodeA.ID))
				Expect(replicasOf("old")).To(BeZero(), "the least recently used idle model goes")
				Expect(replicasOf("recent")).To(BeNumerically("==", 1), "only as many as the estimate needs")
			} else {
				Expect(node.ID).To(Equal(nodeB.ID))
				Expect(unloader.unloadCalls).To(BeEmpty())
				Expect(replicasOf("old") + replicasOf("recent")).To(BeNumerically("==", 2))
			}
		},
		Entry("cluster off, node inherits", false, "", false),
		Entry("cluster off, node allows", false, MemoryEvictionAllow, true),
		Entry("cluster off, node never", false, MemoryEvictionNever, false),
		Entry("cluster on, node inherits", true, "", true),
		Entry("cluster on, node allows", true, MemoryEvictionAllow, true),
		Entry("cluster on, node never", true, MemoryEvictionNever, false),
	)

	It("keeps an admin value over the worker's across a re-registration", func() {
		reregister(nodeA, MemoryEvictionNever)
		allow := MemoryEvictionAllow
		Expect(registry.SetNodeLimits(ctx, nodeA.ID, NodeLimits{DistributedMemoryEviction: &allow})).To(Succeed())
		reregister(nodeA, MemoryEvictionNever) // the worker restarts with its env

		Expect(schedule().ID).To(Equal(nodeA.ID))
		Expect(replicasOf("old")).To(BeZero())

		got, err := registry.Get(ctx, nodeA.ID)
		Expect(err).NotTo(HaveOccurred())
		limits := registry.NodePolicy(got).Limits()
		Expect(limits.DistributedMemoryEviction).To(BeTrue())
		Expect(limits.Sources).To(HaveKeyWithValue("distributed_memory_eviction", LimitSourceOverride))

		inherit := MemoryEvictionInherit
		Expect(registry.SetNodeLimits(ctx, nodeA.ID, NodeLimits{DistributedMemoryEviction: &inherit})).To(Succeed())
		got, err = registry.Get(ctx, nodeA.ID)
		Expect(err).NotTo(HaveOccurred())
		limits = registry.NodePolicy(got).Limits()
		Expect(limits.DistributedMemoryEviction).To(BeFalse(), "inherit clears the admin value, the worker's applies")
		Expect(limits.Sources).To(HaveKeyWithValue("distributed_memory_eviction", LimitSourceWorker))
	})

	It("evicts a model of the same concurrency group first", func() {
		policy.DistributedMemoryEviction = true
		conflicts[model] = []string{"recent"}
		pinTo(nodeA)

		Expect(schedule().ID).To(Equal(nodeA.ID))
		Expect(replicasOf("recent")).To(BeZero())
		Expect(replicasOf("old")).To(BeNumerically("==", 1), "one eviction is enough, and it is the group peer")
	})

	It("never evicts a model that is serving, even with force_eviction_when_busy", func() {
		policy.DistributedMemoryEviction = true
		policy.ForceEvictionWhenBusy = true
		Expect(registry.IncrementInFlight(ctx, nodeA.ID, "old", 0)).To(Succeed())

		Expect(schedule().ID).To(Equal(nodeA.ID))
		Expect(replicasOf("old")).To(BeNumerically("==", 1))
		Expect(replicasOf("recent")).To(BeZero())
	})

	It("loads anyway when eviction cannot make room", func() {
		policy.DistributedMemoryEviction = true
		estimate = 45 * gib // more than node-a frees with its one idle model
		Expect(registry.IncrementInFlight(ctx, nodeA.ID, "old", 0)).To(Succeed())
		pinTo(nodeA)

		Expect(schedule().ID).To(Equal(nodeA.ID))
		Expect(unloader.unloadCalls).To(BeEmpty(), "a partial eviction that cannot make room evicts nothing")
		Expect(replicasOf("old") + replicasOf("recent")).To(BeNumerically("==", 2))
	})

	It("loads anyway when a planned model takes a request before the eviction", func() {
		policy.DistributedMemoryEviction = true
		pinTo(nodeA)
		hooked := &claimHookRegistry{NodeRegistry: registry}
		hooked.afterClaim = func(ctx context.Context, _, _ string) {
			Expect(registry.IncrementInFlight(ctx, nodeA.ID, "old", 0)).To(Succeed())
		}
		r := newRouter()
		r.registry = hooked

		node, err := r.ScheduleAndLoadModel(ctx, model, nil)

		Expect(err).NotTo(HaveOccurred())
		Expect(node.ID).To(Equal(nodeA.ID))
		Expect(replicasOf("old")).To(BeNumerically("==", 1))
	})

	DescribeTable("names the setting when a load runs out of memory on a node that does not evict",
		func(global bool, msg string, hinted bool) {
			policy.DistributedMemoryEviction = global
			pinTo(nodeA)
			estimate = 45 * gib // nothing can make room: the load goes ahead and fails
			backend := &stubBackend{healthResult: true, loadResult: &pb.Result{Success: false, Message: msg}}
			r := NewSmartRouter(registry, SmartRouterOptions{
				Unloader: unloader, ClientFactory: &stubClientFactory{client: backend}, DB: db, PinnedResolver: pinned,
			})
			r.vramEstimator = func(context.Context, *pb.ModelOptions) uint64 { return estimate }

			_, err := r.ScheduleAndLoadModel(ctx, model, nil)

			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(msg))
			if hinted {
				Expect(err.Error()).To(ContainSubstring("node-a ran out of memory"))
				Expect(err.Error()).To(ContainSubstring("distributed_memory_eviction"))
				Expect(err.Error()).To(ContainSubstring("LOCALAI_DISTRIBUTED_MEMORY_EVICTION=allow"))
			} else {
				Expect(err.Error()).NotTo(ContainSubstring("distributed_memory_eviction"))
			}
		},
		Entry("out of memory, eviction off", false, "ggml_backend_cuda_buffer_type_alloc_buffer: cudaMalloc failed: out of memory", true),
		Entry("out of memory, eviction on", true, "ggml_backend_cuda_buffer_type_alloc_buffer: cudaMalloc failed: out of memory", false),
		Entry("another failure, eviction off", false, "unknown model architecture: 'foo'", false),
	)

	Context("a model pinned to a full node (the case of #13366)", func() {
		BeforeEach(func() { pinTo(nodeA) })

		It("evicts there when eviction is allowed, and tells it", func() {
			policy.DistributedMemoryEviction = true
			events := make(chan MemoryEvictionEvent, 4)
			r := newRouter()
			r.SetMemoryEvictionHook(func(ev MemoryEvictionEvent) { events <- ev })

			node, err := r.ScheduleAndLoadModel(ctx, model, nil)

			Expect(err).NotTo(HaveOccurred())
			Expect(node.ID).To(Equal(nodeA.ID))
			Expect(replicasOf("old")).To(BeZero())
			Expect(replicasOf("recent")).To(BeNumerically("==", 1))
			Eventually(events).Should(Receive(Equal(MemoryEvictionEvent{
				Node: "node-a", NodeID: nodeA.ID, Model: model, Evicted: []string{"old"}, Advisory: true,
			})))
		})

		It("loads beside the others when it is not", func() {
			Expect(schedule().ID).To(Equal(nodeA.ID))
			Expect(unloader.unloadCalls).To(BeEmpty())
		})

		It("does not evict on a node that forbids it while the cluster allows it", func() {
			policy.DistributedMemoryEviction = true
			setWorker(nodeA, MemoryEvictionNever)

			Expect(schedule().ID).To(Equal(nodeA.ID))
			Expect(unloader.unloadCalls).To(BeEmpty())
		})
	})
})

// registerNode registers (or registers again) a GPU node with the limits its
// worker reports, and returns the stored row.
func registerNode(ctx context.Context, registry *NodeRegistry, name string, total, available uint64, worker NodeLimits) *BackendNode {
	node := &BackendNode{Name: name, NodeType: NodeTypeBackend, Address: name + ":50051",
		MaxReplicasPerModel: 4, TotalVRAM: total, AvailableVRAM: available}
	node.SetWorkerLimits(worker)
	Expect(registry.Register(ctx, node, true)).To(Succeed())
	fetched, err := registry.GetByName(ctx, name)
	Expect(err).NotTo(HaveOccurred())
	return fetched
}

// loadedAt records a loaded, idle replica last used age ago.
func loadedAt(ctx context.Context, db *gorm.DB, registry *NodeRegistry, node *BackendNode, name string, age time.Duration) {
	Expect(registry.SetNodeModel(ctx, node.ID, name, 0, "loaded", "", 0)).To(Succeed())
	Expect(db.Model(&NodeModel{}).Where("node_id = ? AND model_name = ?", node.ID, name).
		Update("last_used", time.Now().Add(-age)).Error).To(Succeed())
}
