package nodes

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"gorm.io/gorm"
)

// These specs encode the production incident behind this fix: a Jetson Thor
// worker whose models filesystem was 937G/937G/0-avail kept reporting
// `status: healthy`, was picked to host a 70GB model, accepted the staging
// request, transferred ~17GB and only then failed with
// "no space left on device" — 16 minutes after the decision that could never
// have worked.
var _ = Describe("Node disk headroom", func() {
	const gb = uint64(1000 * 1000 * 1000)

	Describe("DiskRequirementFor", func() {
		It("demands the model's payload plus a safety margin", func() {
			// A 70GB checkpoint must require MORE than 70GB free: the staging
			// write is not the only thing landing on that filesystem.
			req := DiskRequirementFor(int64(70 * gb))
			Expect(req).To(BeNumerically(">", 70*gb))
			// ...but the margin must stay modest, or a tight-but-usable node
			// gets stranded out of rotation.
			Expect(req).To(BeNumerically("<", 80*gb))
		})

		It("falls back to a small absolute floor when the model size is unknown", func() {
			// Bare-HF-repo models have no local payload to stat. We must not
			// demand 0 (which lets a completely full node back in) nor
			// something large (which would strand a healthy small node).
			req := DiskRequirementFor(0)
			Expect(req).To(BeNumerically(">", 0))
			Expect(req).To(BeNumerically("<=", 4*gb))
		})
	})

	Describe("diskRequirementForMissing", func() {
		It("keeps only the minimum margin when the node already holds every file", func() {
			Expect(diskRequirementForMissing(0)).To(Equal(diskHeadroomMinMarginBytes))
		})

		It("demands the missing bytes plus the usual margin", func() {
			Expect(diskRequirementForMissing(int64(10 * gb))).To(Equal(DiskRequirementFor(int64(10 * gb))))
		})
	})

	Describe("nodesWithDiskHeadroomFor", func() {
		It("applies each node's own requirement and names what a dropped node needs", func() {
			holds := BackendNode{ID: "a", Name: "worker-holds", TotalDisk: 100 * gb, AvailableDisk: 5 * gb}
			empty := BackendNode{ID: "b", Name: "worker-empty", TotalDisk: 100 * gb, AvailableDisk: 5 * gb}
			need := map[string]uint64{"a": 2 * gb, "b": 74 * gb}

			fit, short := nodesWithDiskHeadroomFor([]BackendNode{holds, empty}, func(n BackendNode) uint64 { return need[n.ID] })

			Expect(nodeNames(fit)).To(ConsistOf("worker-holds"))
			Expect(short).To(HaveLen(1))
			Expect(short[0]).To(HavePrefix("worker-empty needs"))
		})

		It("does not count the space a worker could reclaim", func() {
			// The reclaimable figure can include the files of the model being
			// placed, which the requirement already counts as held.
			n := BackendNode{ID: "a", Name: "worker-reclaims", TotalDisk: 100 * gb, AvailableDisk: 5 * gb, ReclaimableDisk: 60 * gb}

			fit, short := nodesWithDiskHeadroomFor([]BackendNode{n}, func(BackendNode) uint64 { return 10 * gb })

			Expect(fit).To(BeEmpty())
			Expect(short).To(HaveLen(1))
		})
	})

	Describe("nodesWithDiskHeadroom", func() {
		It("drops a node whose models filesystem is full", func() {
			full := BackendNode{
				Name: "nvidia-thor", TotalDisk: 937 * gb, AvailableDisk: 0,
			}
			roomy := BackendNode{
				Name: "worker-roomy", TotalDisk: 2000 * gb, AvailableDisk: 1200 * gb,
			}

			fit := nodesWithDiskHeadroom([]BackendNode{full, roomy}, DiskRequirementFor(int64(70*gb)))

			Expect(nodeNames(fit)).To(ConsistOf("worker-roomy"))
		})

		It("drops a node that is merely too small for THIS model but keeps it for a smaller one", func() {
			tight := BackendNode{Name: "worker-tight", TotalDisk: 100 * gb, AvailableDisk: 20 * gb}

			big := nodesWithDiskHeadroom([]BackendNode{tight}, DiskRequirementFor(int64(70*gb)))
			Expect(big).To(BeEmpty())

			small := nodesWithDiskHeadroom([]BackendNode{tight}, DiskRequirementFor(int64(2*gb)))
			Expect(nodeNames(small)).To(ConsistOf("worker-tight"))
		})

		It("keeps nodes that do not report disk at all", func() {
			// A pre-upgrade worker reports total_disk == 0. Excluding it would
			// take the whole cluster out of rotation on a rolling upgrade.
			legacy := BackendNode{Name: "worker-legacy", TotalDisk: 0, AvailableDisk: 0}

			fit := nodesWithDiskHeadroom([]BackendNode{legacy}, DiskRequirementFor(int64(70*gb)))

			Expect(nodeNames(fit)).To(ConsistOf("worker-legacy"))
		})
	})

	Describe("NarrowByDiskHeadroom", func() {
		var (
			db       *gorm.DB
			registry *NodeRegistry
		)

		BeforeEach(func() {
			if runtime.GOOS == "darwin" {
				Skip("testcontainers requires Docker, not available on macOS CI")
			}
			db = testutil.SetupTestDB()
			var err error
			registry, err = NewNodeRegistry(db)
			Expect(err).ToNot(HaveOccurred())
		})

		seed := func(ctx context.Context, name string, totalDisk, availDisk uint64) string {
			node := &BackendNode{
				Name:          name,
				NodeType:      NodeTypeBackend,
				Address:       "10.0.0.1:50051",
				TotalDisk:     totalDisk,
				AvailableDisk: availDisk,
			}
			Expect(registry.Register(ctx, node, true)).To(Succeed())
			return node.ID
		}

		It("removes a full node from the candidate set", func(ctx SpecContext) {
			fullID := seed(ctx, "nvidia-thor", 937*gb, 0)
			roomyID := seed(ctx, "worker-roomy", 2000*gb, 1200*gb)

			got, err := registry.NarrowByDiskHeadroom(ctx, []string{fullID, roomyID}, DiskRequirementFor(int64(70*gb)))

			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(ConsistOf(roomyID))
		})

		It("fails with a capacity error naming the shortfall when no node can store the model", func(ctx SpecContext) {
			fullID := seed(ctx, "nvidia-thor", 937*gb, 0)

			_, err := registry.NarrowByDiskHeadroom(ctx, []string{fullID}, DiskRequirementFor(int64(70*gb)))

			Expect(err).To(MatchError(ErrInsufficientDisk))
			// The operator must learn this at scheduling time, with the numbers
			// that made the decision — not 16 minutes into a transfer.
			Expect(err.Error()).To(ContainSubstring("nvidia-thor"))
		})

		It("keeps a node whose own requirement fits, with a requirement per node", func(ctx SpecContext) {
			holdsID := seed(ctx, "worker-holds", 937*gb, 5*gb)
			emptyID := seed(ctx, "worker-empty", 937*gb, 5*gb)
			need := map[string]uint64{holdsID: diskRequirementForMissing(0), emptyID: DiskRequirementFor(int64(70 * gb))}

			got, err := registry.NarrowByDiskHeadroomFor(ctx, []string{holdsID, emptyID}, func(n BackendNode) uint64 { return need[n.ID] })

			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(ConsistOf(holdsID))
		})
	})
})

var _ = Describe("scheduling a model onto a cluster without disk headroom", func() {
	var (
		reg      *fakeModelRouter
		backend  *holdBackend
		unloader *fakeUnloader
		router   *SmartRouter
		dir      string
	)

	BeforeEach(func() {
		reg = &fakeModelRouter{findAndLockErr: errors.New("not found")}
		reg.findIdleNode = &BackendNode{ID: "n1", Name: "nvidia-thor", Address: "10.0.0.1:50051"}
		backend = &holdBackend{}
		unloader = &fakeUnloader{
			installReply: &workerctl.BackendInstallReply{Success: true, Address: "10.0.0.1:9001"},
		}
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:      unloader,
			ClientFactory: &holdClientFactory{client: backend},
		})
		dir = GinkgoT().TempDir()
	})

	route := func(modelFile string) error {
		_, err := router.Route(context.Background(), "longcat-video-avatar-1.5", "models/big.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/big.gguf", ModelFile: modelFile}, false)

		return err
	}

	It("fails at scheduling time instead of installing a backend it cannot feed", func() {
		reg.narrowByDiskErr = fmt.Errorf("%w: nvidia-thor has 0 B free of 937.0 GB", ErrInsufficientDisk)

		err := route(sparseCheckpoint(dir, "big.gguf", 70<<30))

		Expect(err).To(MatchError(ErrInsufficientDisk))
		// The whole point is that nothing expensive happened: no backend
		// install, so no staging, so no 17GB transferred over 16 minutes
		// before the truth surfaced.
		Expect(unloader.installCalls).To(BeEmpty())
	})

	It("restores the pre-check behaviour when the operator disables the knob", func() {
		// LOCALAI_DISTRIBUTED_DISK_HEADROOM_CHECK=false (or the runtime
		// toggle) must give back exactly today's behaviour: the node that
		// lacks space IS selected and the load proceeds.
		reg.narrowByDiskErr = fmt.Errorf("%w: nvidia-thor has 0 B free of 937.0 GB", ErrInsufficientDisk)
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:            unloader,
			ClientFactory:       &holdClientFactory{client: backend},
			DiskHeadroomEnabled: func() bool { return false },
		})

		Expect(route(sparseCheckpoint(dir, "big.gguf", 70<<30))).To(Succeed())
		Expect(unloader.installCalls).To(HaveLen(1))
	})

	It("still evaluates the check when disabled, so the operator is not left blind", func() {
		// Disabled means "do not block", NOT "do not look". A silently
		// disabled safety check is how the original bug stayed invisible.
		reg.narrowByDiskErr = fmt.Errorf("%w: nvidia-thor has 0 B free of 937.0 GB", ErrInsufficientDisk)
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:            unloader,
			ClientFactory:       &holdClientFactory{client: backend},
			DiskHeadroomEnabled: func() bool { return false },
		})

		Expect(route(sparseCheckpoint(dir, "big.gguf", 70<<30))).To(Succeed())
		Expect(reg.narrowByDiskRequired).ToNot(BeEmpty(),
			"the disabled check must still run so it can warn about the shortfall")
	})

	It("reads the toggle live, so a runtime change applies without a restart", func() {
		// The router is constructed ONCE; the operator flips the setting
		// afterwards. Snapshotting the value at construction would make the
		// runtime setting a lie.
		enabled := true
		reg.narrowByDiskErr = fmt.Errorf("%w: nvidia-thor has 0 B free of 937.0 GB", ErrInsufficientDisk)
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:            unloader,
			ClientFactory:       &holdClientFactory{client: backend},
			DiskHeadroomEnabled: func() bool { return enabled },
		})

		Expect(route(sparseCheckpoint(dir, "big.gguf", 70<<30))).To(MatchError(ErrInsufficientDisk))

		enabled = false
		Expect(route(sparseCheckpoint(dir, "big2.gguf", 70<<30))).To(Succeed())
	})

	It("skips the check in shared-models mode, where nothing is staged to the worker", func() {
		// With LOCALAI_DISTRIBUTED_SHARED_MODELS every node mounts the same
		// models directory and stageModelFiles uploads nothing, so demanding
		// 73GB free per node would reject a cluster that needs no new bytes
		// at all.
		reg.narrowByDiskErr = fmt.Errorf("%w: nvidia-thor has 0 B free of 937.0 GB", ErrInsufficientDisk)
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:      unloader,
			ClientFactory: &holdClientFactory{client: backend},
			SharedModels:  true,
		})

		Expect(route(sparseCheckpoint(dir, "big.gguf", 70<<30))).To(Succeed())
		Expect(reg.narrowByDiskRequired).To(BeEmpty(),
			"shared-models mode stages nothing, so the check must not run at all")
	})

	It("sizes the disk requirement from the model, not from a fixed threshold", func() {
		Expect(route(sparseCheckpoint(dir, "big.gguf", 70<<30))).To(Succeed())

		Expect(reg.narrowByDiskRequired).ToNot(BeEmpty())
		// A 70 GiB checkpoint must ask for more than 70 GiB of free space.
		Expect(reg.narrowByDiskRequired[0]).To(BeNumerically(">", uint64(70)<<30))
	})
})

// A model unloaded from a node keeps its staged files there, and the next load
// of it on that node uploads nothing. Demanding the whole payload again would
// refuse the node that needs the fewest new bytes of all.
var _ = Describe("scheduling a model onto a node that already holds its files", func() {
	var (
		reg      *fakeModelRouter
		unloader *fakeUnloader
		stager   *sizingFileStager
		router   *SmartRouter
		dir      string
	)

	BeforeEach(func() {
		reg = &fakeModelRouter{findAndLockErr: errors.New("not found")}
		reg.findIdleNode = &BackendNode{ID: "n1", Name: "worker-1", Address: "10.0.0.1:50051"}
		// The whole payload does not fit anywhere...
		reg.narrowByDiskErr = fmt.Errorf("%w: worker-1 has 5.0 GB free of 100.0 GB", ErrInsufficientDisk)
		// ...and this is what the node really has.
		reg.diskNodes = []BackendNode{{ID: "n1", Name: "worker-1", TotalDisk: 100 << 30, AvailableDisk: 5 << 30}}
		unloader = &fakeUnloader{
			installReply: &workerctl.BackendInstallReply{Success: true, Address: "10.0.0.1:9001"},
		}
		stager = &sizingFileStager{}
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:      unloader,
			ClientFactory: &holdClientFactory{client: &holdBackend{}},
			FileStager:    stager,
		})
		dir = GinkgoT().TempDir()
	})

	route := func() error {
		_, err := router.Route(context.Background(), "big", "models/big.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/big.gguf", ModelFile: sparseCheckpoint(dir, "big.gguf", 70<<30)}, false)
		return err
	}

	It("places the model when the node holds the whole file, keeping only the minimum margin", func() {
		stager.held = 70 << 30

		Expect(route()).To(Succeed())
		Expect(reg.diskRequiredFor).To(HaveKeyWithValue("n1", diskRequirementForMissing(0)))
		Expect(unloader.installCalls).To(HaveLen(1))
	})

	It("demands only the part of a file the node is missing", func() {
		stager.held = 60 << 30

		Expect(route()).To(MatchError(ErrInsufficientDisk))
		Expect(reg.diskRequiredFor).To(HaveKeyWithValue("n1", DiskRequirementFor(10<<30)))
		Expect(unloader.installCalls).To(BeEmpty())
	})

	It("still refuses a node that holds none of the files", func() {
		Expect(route()).To(MatchError(ErrInsufficientDisk))
		Expect(reg.diskRequiredFor).To(HaveKeyWithValue("n1", DiskRequirementFor(70<<30)))
		Expect(unloader.installCalls).To(BeEmpty())
	})

	It("counts a file in full when the node cannot report its size", func() {
		stager.held = 70 << 30
		stager.err = errors.New("node unreachable")

		Expect(route()).To(MatchError(ErrInsufficientDisk))
		Expect(reg.diskRequiredFor).To(HaveKeyWithValue("n1", DiskRequirementFor(70<<30)))
	})

	It("asks for the file under the key staging stores it under", func() {
		stager.held = 70 << 30

		Expect(route()).To(Succeed())
		Expect(stager.sizedKeys).ToNot(BeEmpty())
		Expect(stager.ensureCalls).ToNot(BeEmpty())
		Expect(stager.sizedKeys[0]).To(Equal(stager.ensureCalls[0].key))
	})

	It("asks no node anything when a node has room for the whole payload", func() {
		reg.narrowByDiskErr = nil

		Expect(route()).To(Succeed())
		Expect(stager.sizedKeys).To(BeEmpty())
	})

	It("asks no node anything when the check is disabled", func() {
		router = NewSmartRouter(reg, SmartRouterOptions{
			Unloader:            unloader,
			ClientFactory:       &holdClientFactory{client: &holdBackend{}},
			FileStager:          stager,
			DiskHeadroomEnabled: func() bool { return false },
		})

		Expect(route()).To(Succeed())
		Expect(stager.sizedKeys).To(BeEmpty())
	})

	It("tags the size probes with the model being placed", func() {
		stager.held = 70 << 30

		Expect(route()).To(Succeed())
		Expect(stager.models).ToNot(BeEmpty())
		Expect(stager.models).To(HaveEach("big"))
	})

	It("keeps the refusal when the registry cannot be read for the recheck", func() {
		stager.held = 70 << 30
		reg.diskForErr = errors.New("connection reset")

		Expect(route()).To(MatchError(ErrInsufficientDisk))
		Expect(unloader.installCalls).To(BeEmpty())
	})

	It("stops asking once the route reports that it cannot tell sizes", func() {
		stager.err = errors.ErrUnsupported
		reg.diskNodes = append(reg.diskNodes, BackendNode{ID: "n2", Name: "worker-2", TotalDisk: 100 << 30, AvailableDisk: 5 << 30})

		Expect(route()).To(MatchError(ErrInsufficientDisk))
		Expect(stager.sizedKeys).To(HaveLen(1))
		Expect(reg.diskRequiredFor).To(HaveKeyWithValue("n2", DiskRequirementFor(70<<30)))
	})

	It("reports a cancelled placement as cancelled, not as a lack of disk", func() {
		// A request's own cancellation does not reach placement (the load runs
		// detached from it); the load deadline and the reconciler's context do.
		ctx, cancel := context.WithCancel(context.Background())
		stager.held = 70 << 30
		stager.onSize = cancel

		_, err := router.narrowByDiskHeadroom(ctx, "big",
			&pb.ModelOptions{Model: "models/big.gguf", ModelFile: sparseCheckpoint(dir, "big.gguf", 70<<30)}, nil)
		Expect(err).To(MatchError(context.Canceled))
	})
})

// sizingFileStager reports that every node holds `held` bytes of every key.
type sizingFileStager struct {
	fakeFileStager
	held      int64
	err       error
	onSize    func()
	sizedKeys []string
	models    []string
}

func (s *sizingFileStager) RemoteFileSize(ctx context.Context, _, key string) (int64, error) {
	s.models = append(s.models, stagingModel(ctx))
	s.sizedKeys = append(s.sizedKeys, key)
	if s.onSize != nil {
		s.onSize()
	}
	return s.held, s.err
}

func nodeNames(list []BackendNode) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		out = append(out, n.Name)
	}
	return out
}
