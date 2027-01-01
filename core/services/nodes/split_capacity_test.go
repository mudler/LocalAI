// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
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

var _ = Describe("Usable split-worker capacity", func() {
	const (
		gib  = uint64(1) << 30
		node = "gpu-split"
	)
	var (
		ctx      context.Context
		db       *gorm.DB
		registry *NodeRegistry
	)

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		db, err = sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "nodes.db")+"?_busy_timeout=5000", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		registry, err = NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	register := func(name string, total, available uint64, budget string) *BackendNode {
		GinkgoHelper()
		n := &BackendNode{
			Name: name, NodeType: NodeTypeBackend, Address: name + ":50051", SplitServer: true,
			TotalVRAM: total, AvailableVRAM: available, VRAMBudget: budget, VRAMBudgetManuallySet: budget != "",
			MaxReplicasPerModel: 4,
		}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		got, err := registry.GetByName(ctx, name)
		Expect(err).ToNot(HaveOccurred())
		return got
	}
	setAttachments := func(list *[]SplitAttachment) {
		registry.SetSplitAttachmentSource(func(context.Context) ([]SplitAttachment, error) { return *list, nil })
	}
	report := func(nodeID string, workers ...workerctl.SplitWorkerReport) {
		Expect(registry.SetSplitReport(ctx, nodeID, workerctl.SplitReport{PeerID: "peer-node", Workers: workers})).To(Succeed())
	}
	online := func(id, engine string, memory uint64) workerctl.SplitWorkerReport {
		return workerctl.SplitWorkerReport{
			DeviceID: id, Engine: engine, State: "online", MemoryBytes: memory,
			Path: workerctl.SplitPath{Kind: "direct"},
		}
	}

	It("adds only usable online workers of the matching engine, without double counting", func() {
		n := register(node, 24*gib, 8*gib, "")
		relayed := workerctl.SplitWorkerReport{
			DeviceID: "d-slow", Engine: "llama", State: "online", MemoryBytes: 8 * gib,
			Path: workerctl.SplitPath{Kind: "relayed"},
		}
		public := workerctl.SplitWorkerReport{
			DeviceID: "d-public", Engine: "llama", State: "online", MemoryBytes: 8 * gib,
			Path: workerctl.SplitPath{Kind: "relayed", Limited: true}, OwnRelay: false,
		}
		slow := workerctl.SplitWorkerReport{
			DeviceID: "d-slow-state", Engine: "llama", State: "slow", MemoryBytes: 8 * gib,
			Path: workerctl.SplitPath{Kind: "relayed"},
		}
		offline := workerctl.SplitWorkerReport{
			DeviceID: "d-offline", Engine: "llama", State: "offline", MemoryBytes: 8 * gib,
		}
		detached := online("d-detached", "llama", 16*gib)
		mismatch := workerctl.SplitWorkerReport{
			DeviceID: "d-mismatch", Engine: "mlx", State: "online", MemoryBytes: 8 * gib,
			Path: workerctl.SplitPath{Kind: "direct"},
		}
		report(n.ID,
			online("d-llama", "llama", 24*gib),
			online("d-llama", "llama", 24*gib), // duplicate report entry
			online("d-mlx", "mlx", 96*gib),
			relayed, public, slow, offline, detached, mismatch,
		)
		list := []SplitAttachment{
			{DeviceID: "d-llama", NodeID: n.ID, Engine: "llama"},
			{DeviceID: "d-mlx", NodeID: n.ID, Engine: "mlx"},
			{DeviceID: "d-slow", NodeID: n.ID, Engine: "llama", AllowSlowPath: false},
			{DeviceID: "d-public", NodeID: n.ID, Engine: "llama", AllowSlowPath: true},
			{DeviceID: "d-slow-state", NodeID: n.ID, Engine: "llama", AllowSlowPath: true},
			{DeviceID: "d-offline", NodeID: n.ID, Engine: "llama", AllowSlowPath: true},
			{DeviceID: "d-mismatch", NodeID: n.ID, Engine: "llama"},
		}
		setAttachments(&list)

		llama, err := registry.SplitMemoryForEngine(ctx, SplitEngineLlama, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(llama).To(HaveKeyWithValue(n.ID, uint64(24*gib)))
		mlx, err := registry.SplitMemoryForEngine(ctx, SplitEngineMLX, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(mlx).To(HaveKeyWithValue(n.ID, uint64(96*gib)))
		// No engine or a backend that does not split has no extra memory.
		none, err := registry.SplitMemoryForEngine(ctx, "vllm", nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(none).To(BeEmpty())

		extras, err := registry.GetWithExtras(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(extras.SplitCapacity).To(HaveLen(2))
		Expect(extras.SplitCapacity[0]).To(Equal(NodeSplitCapacity{
			Engine: SplitEngineLlama, Workers: 1, MemoryBytes: 24 * gib,
			LocalTotalBytes: 24 * gib, LocalAvailableBytes: 8 * gib,
			CombinedTotalBytes: 48 * gib, CombinedAvailableBytes: 32 * gib,
		}))
		Expect(extras.SplitCapacity[1]).To(Equal(NodeSplitCapacity{
			Engine: SplitEngineMLX, Workers: 1, MemoryBytes: 96 * gib,
			LocalTotalBytes: 24 * gib, LocalAvailableBytes: 8 * gib,
			CombinedTotalBytes: 120 * gib, CombinedAvailableBytes: 104 * gib,
		}))
	})

	It("counts a relayed worker only after Use anyway, and stops when it is detached, stale or offline", func() {
		n := register(node, 24*gib, 8*gib, "")
		relayed := workerctl.SplitWorkerReport{
			DeviceID: "d-relay", Engine: "llama", State: "online", MemoryBytes: 16 * gib,
			Path: workerctl.SplitPath{Kind: "relayed"},
		}
		report(n.ID, relayed)
		list := []SplitAttachment{{DeviceID: "d-relay", NodeID: n.ID, Engine: "llama", AllowSlowPath: false}}
		setAttachments(&list)
		m, _ := registry.SplitMemoryForEngine(ctx, SplitEngineLlama, []string{n.ID})
		Expect(m).To(BeEmpty(), "a slow relay needs the administrator's Use anyway")

		list[0].AllowSlowPath = true
		setAttachments(&list)
		m, _ = registry.SplitMemoryForEngine(ctx, SplitEngineLlama, []string{n.ID})
		Expect(m).To(HaveKeyWithValue(n.ID, uint64(16*gib)))

		// Detached in the store while the last report still shows online.
		list = nil
		setAttachments(&list)
		m, _ = registry.SplitMemoryForEngine(ctx, SplitEngineLlama, []string{n.ID})
		Expect(m).To(BeEmpty(), "a detached worker stops counting at once")

		list = []SplitAttachment{{DeviceID: "d-relay", NodeID: n.ID, Engine: "llama", AllowSlowPath: true}}
		setAttachments(&list)
		Expect(db.Model(&NodeSplitReport{}).Where("node_id = ?", n.ID).
			Update("updated_at", time.Now().Add(-SplitReportStale-time.Second)).Error).To(Succeed())
		m, _ = registry.SplitMemoryForEngine(ctx, SplitEngineLlama, []string{n.ID})
		Expect(m).To(BeEmpty(), "a stale report adds nothing")

		report(n.ID, workerctl.SplitWorkerReport{
			DeviceID: "d-relay", Engine: "llama", State: "offline", MemoryBytes: 16 * gib,
			Path: workerctl.SplitPath{Kind: "direct"},
		})
		m, _ = registry.SplitMemoryForEngine(ctx, SplitEngineLlama, []string{n.ID})
		Expect(m).To(BeEmpty(), "an offline worker adds nothing")
	})

	It("keeps the node budget and the soft reservation when split memory is counted", func() {
		n := register(node, 16*gib, 16*gib, "50%")
		report(n.ID, online("d1", "llama", 24*gib))
		list := []SplitAttachment{{DeviceID: "d1", NodeID: n.ID, Engine: "llama"}}
		setAttachments(&list)

		extras, err := registry.GetWithExtras(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(extras.SplitCapacity).To(HaveLen(1))
		// 50% of 16 GiB is the local ceiling; the split worker adds to it.
		Expect(extras.SplitCapacity[0].LocalTotalBytes).To(Equal(uint64(8 * gib)))
		Expect(extras.SplitCapacity[0].CombinedTotalBytes).To(Equal(uint64(32 * gib)))

		Expect(registry.ReserveVRAMForEngine(ctx, n.ID, 28*gib, SplitEngineLlama)).To(Succeed())
		got, err := registry.Get(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ReservedVRAM).To(Equal(uint64(28 * gib)))
		Expect(registry.ReserveVRAMForEngine(ctx, n.ID, 5*gib, SplitEngineLlama)).To(MatchError(ErrInsufficientVRAM))
		Expect(registry.ReleaseVRAM(ctx, n.ID, 4*gib)).To(Succeed())
		Expect(registry.ReserveVRAMForEngine(ctx, n.ID, 4*gib, SplitEngineLlama)).To(Succeed())
	})

	It("places a compatible model on a node whose attached workers make room", func() {
		n := register(node, 16*gib, 8*gib, "")
		report(n.ID, online("d1", "llama", 24*gib))
		list := []SplitAttachment{{DeviceID: "d1", NodeID: n.ID, Engine: "llama"}}
		setAttachments(&list)

		blob, err := proto.Marshal(&pb.ModelOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(registry.UpsertModelLoadInfo(ctx, "split-model", "llama-cpp", blob)).To(Succeed())
		unloader := &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "127.0.0.1:9001"}}
		router := NewSmartRouter(registry, SmartRouterOptions{
			Unloader: unloader, ClientFactory: &stubClientFactory{client: &stubBackend{healthResult: true, loadResult: &pb.Result{Success: true}}}, DB: db,
		})
		router.vramEstimator = func(context.Context, *pb.ModelOptions) uint64 { return 28 * gib }

		// A worker disappearing after selection must stop a strict load.
		plan, err := router.placeNewReplica(ctx, "llama-cpp", "split-model", &pb.ModelOptions{}, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		report(n.ID)
		_, err = router.installPlacement(ctx, plan, "llama-cpp", "split-model", &pb.ModelOptions{})
		Expect(err).To(MatchError(ErrInsufficientMemory))
		report(n.ID, online("d1", "llama", 24*gib))

		placed, err := router.ScheduleAndLoadModel(ctx, "split-model", nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(placed.ID).To(Equal(n.ID))
		got, err := registry.Get(ctx, n.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ReservedVRAM).To(Equal(uint64(28*gib)), "the reservation covers the combined capacity")
	})

	It("does not count split workers for a backend that cannot use them, or after they go away", func() {
		n := register(node, 16*gib, 8*gib, "")
		report(n.ID, online("d1", "llama", 24*gib))
		list := []SplitAttachment{{DeviceID: "d1", NodeID: n.ID, Engine: "llama"}}
		setAttachments(&list)
		blob, err := proto.Marshal(&pb.ModelOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(registry.UpsertModelLoadInfo(ctx, "vllm-model", "vllm", blob)).To(Succeed())

		newRouter := func() *SmartRouter {
			unloader := &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "127.0.0.1:9001"}}
			r := NewSmartRouter(registry, SmartRouterOptions{
				Unloader: unloader, ClientFactory: &stubClientFactory{client: &stubBackend{healthResult: true, loadResult: &pb.Result{Success: true}}}, DB: db,
			})
			r.vramEstimator = func(context.Context, *pb.ModelOptions) uint64 { return 28 * gib }
			return r
		}

		_, err = newRouter().ScheduleAndLoadModel(ctx, "vllm-model", nil)
		Expect(err).To(MatchError(ErrInsufficientMemory), "vLLM never uses llama.cpp RPC workers")

		Expect(registry.UpsertModelLoadInfo(ctx, "llama-model", "llama-cpp", blob)).To(Succeed())
		list = nil
		setAttachments(&list)
		_, err = newRouter().ScheduleAndLoadModel(ctx, "llama-model", nil)
		Expect(err).To(MatchError(ErrInsufficientMemory), "a detached worker no longer adds memory")

		list = []SplitAttachment{{DeviceID: "d1", NodeID: n.ID, Engine: "llama"}}
		setAttachments(&list)
		report(n.ID, workerctl.SplitWorkerReport{DeviceID: "d1", Engine: "llama", State: "offline", MemoryBytes: 24 * gib})
		_, err = newRouter().ScheduleAndLoadModel(ctx, "llama-model", nil)
		Expect(err).To(MatchError(ErrInsufficientMemory), "an offline worker no longer adds memory")
	})

	It("honours a model that names its own RPC servers instead of the attached workers", func() {
		Expect(SplitEngineForModel("llama-cpp", &pb.ModelOptions{Options: []string{"grpc_servers:none"}})).To(BeEmpty())
		Expect(SplitEngineForModel("llama-cpp", &pb.ModelOptions{Options: []string{"grpc_servers:127.0.0.1:50052"}})).To(BeEmpty())
		Expect(SplitEngineForModel("llama-cpp", &pb.ModelOptions{Options: []string{"ctx_size:4096"}})).To(Equal(SplitEngineLlama))
		Expect(SplitEngineForModel("mlx-distributed", &pb.ModelOptions{Options: []string{"hostfile:hosts.json"}})).To(BeEmpty())
		Expect(SplitEngineForModel("mlx-distributed", &pb.ModelOptions{Options: []string{"distributed_backend:jaccl"}})).To(BeEmpty())
		Expect(SplitEngineForModel("mlx-distributed", &pb.ModelOptions{})).To(Equal(SplitEngineMLX))
		Expect(SplitEngineForBackend("cuda12-llama-cpp")).To(Equal(SplitEngineLlama))
		Expect(SplitEngineForBackend("ik-llama-cpp")).To(BeEmpty())
		Expect(SplitEngineForBackend("mlx")).To(BeEmpty())
	})
})
