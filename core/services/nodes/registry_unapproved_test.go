package nodes

import (
	"context"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// A worker that is not approved must never be chosen, whatever memory it
// reports. These specs use the pure-Go SQLite registry, so they need no
// container.
var _ = Describe("Selecting a worker that is approved and healthy", func() {
	const gib = uint64(1) << 30
	var (
		ctx      context.Context
		db       *gorm.DB
		registry *NodeRegistry
	)

	register := func(name string, vram uint64, autoApprove bool) *BackendNode {
		n := &BackendNode{
			Name: name, NodeType: NodeTypeBackend, Address: name + ":50051",
			TotalVRAM: vram, AvailableVRAM: vram, TotalRAM: vram,
		}
		Expect(registry.Register(ctx, n, autoApprove)).To(Succeed())
		return n
	}
	status := func(n *BackendNode) string {
		got, err := registry.Get(ctx, n.ID)
		Expect(err).NotTo(HaveOccurred())
		return got.Status
	}

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		registry, err = NewNodeRegistry(db)
		Expect(err).NotTo(HaveOccurred())
	})

	// pick runs every selection function of the registry that ranks workers.
	pick := func(ids []string) map[string]*BackendNode {
		out := map[string]*BackendNode{}
		out["FindNodeWithVRAM"], _ = registry.FindNodeWithVRAM(ctx, 1*gib)
		out["FindIdleNode"], _ = registry.FindIdleNode(ctx)
		out["FindLeastLoadedNode"], _ = registry.FindLeastLoadedNode(ctx)
		out["FindNodeWithVRAMFromSet"], _ = registry.FindNodeWithVRAMFromSet(ctx, 1*gib, ids)
		out["FindIdleNodeFromSet"], _ = registry.FindIdleNodeFromSet(ctx, ids)
		out["FindLeastLoadedNodeFromSet"], _ = registry.FindLeastLoadedNodeFromSet(ctx, ids)
		return out
	}

	It("picks the approved 24 GB worker over an unapproved 1024 GB one", func() {
		approved := register("approved", 24*gib, true)
		unapproved := register("unapproved", 1024*gib, false)
		Expect(status(unapproved)).To(Equal(StatusPending))

		for fn, n := range pick([]string{approved.ID, unapproved.ID}) {
			Expect(n).NotTo(BeNil(), fn)
			Expect(n.ID).To(Equal(approved.ID), fn)
		}
	})

	It("picks no worker when only unapproved workers exist", func() {
		a := register("pending-a", 1024*gib, false)
		b := register("pending-b", 512*gib, false)

		for fn, n := range pick([]string{a.ID, b.ID}) {
			Expect(n).To(BeNil(), fn)
		}
		_, err := registry.FindNodeWithVRAM(ctx, 1*gib)
		Expect(err).To(HaveOccurred())
		mem, err := registry.HealthyNodeMemory(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(mem).To(BeNil())
	})

	It("keeps an unapproved worker pending when it goes offline and registers again", func() {
		approved := register("approved", 24*gib, true)
		unapproved := register("unapproved", 1024*gib, false)

		// The graceful shutdown of the worker, then its restart.
		Expect(registry.MarkOffline(ctx, unapproved.ID)).To(Succeed())
		Expect(status(unapproved)).To(Equal(StatusPending))
		register("unapproved", 1024*gib, false)
		Expect(status(unapproved)).To(Equal(StatusPending))

		for fn, n := range pick([]string{approved.ID, unapproved.ID}) {
			Expect(n).NotTo(BeNil(), fn)
			Expect(n.ID).To(Equal(approved.ID), fn)
		}
	})

	It("does not let the health monitor promote an unapproved worker", func() {
		unapproved := register("unapproved", 1024*gib, false)

		Expect(registry.MarkUnhealthy(ctx, unapproved.ID)).To(Succeed())
		// Upstream refuses the promotion with ErrNodeNotApproved.
		Expect(registry.MarkHealthy(ctx, unapproved.ID)).To(MatchError(ErrNodeNotApproved))
		Expect(status(unapproved)).To(Equal(StatusPending))
	})

	It("selects the worker once an administrator approves it", func() {
		approved := register("approved", 24*gib, true)
		lent := register("lent", 1024*gib, false)
		Expect(registry.MarkOffline(ctx, lent.ID)).To(Succeed())
		Expect(registry.ApproveNode(ctx, lent.ID)).To(Succeed())

		n, err := registry.FindNodeWithVRAM(ctx, 1*gib)
		Expect(err).NotTo(HaveOccurred())
		Expect(n.ID).To(Equal(lent.ID))
		Expect(n.ID).NotTo(Equal(approved.ID))
	})

	It("still reports an unknown node as not found", func() {
		Expect(registry.MarkOffline(ctx, "does-not-exist")).To(MatchError(ContainSubstring("not found")))
	})
})
