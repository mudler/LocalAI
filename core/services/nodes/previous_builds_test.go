package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/system"
)

// The previous builds of a cluster whose workers differ: SQLite only, so they
// need no container.
var _ = Describe("Previous builds on the workers", func() {
	const backend = "llama-cpp"
	var (
		ctx      context.Context
		db       *gorm.DB
		registry *NodeRegistry
		nats     *scriptedMessagingClient
		mgr      *DistributedBackendManager
	)

	register := func(name, address string) *BackendNode {
		GinkgoHelper()
		n := &BackendNode{Name: name, NodeType: NodeTypeBackend, Address: address}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		got, err := registry.GetByName(ctx, name)
		Expect(err).ToNot(HaveOccurred())
		return got
	}
	keeps := func(n *BackendNode, version, previous, change string) {
		nats.scriptReply(messaging.SubjectNodeBackendList(n.ID), workerctl.BackendListReply{KeepsPrevious: true, Backends: []workerctl.NodeBackendInfo{{
			Name: backend, Version: version, Previous: &workerctl.PreviousBuild{Version: previous, ReplacedAt: time.Unix(1700000000, 0), ChangeID: change, Size: 10},
		}}})
	}
	asked := func() []string {
		var out []string
		for _, c := range nats.calls {
			var req workerctl.BackendPreviousRequest
			if json.Unmarshal(c.Data, &req) == nil && req.Action != "" {
				out = append(out, c.Subject)
			}
		}
		return out
	}
	op := func() *galleryop.ManagementOp[gallery.GalleryBackend, any] {
		return &galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "op-2", GalleryElementName: backend}
	}

	var ready, second, older, away, without *BackendNode

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		db, err = gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		sqlDB.SetMaxOpenConns(1)
		registry, err = NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		nats = newScriptedMessagingClient()
		mgr = &DistributedBackendManager{local: stubLocalBackendManager{}, registry: registry, systemState: &system.SystemState{},
			adapter: NewRemoteUnloaderAdapter(nil, nats, 3*time.Minute, 15*time.Minute), maxConcurrent: func() int { return 1 }}

		ready, second = register("a-ready", "10.0.0.1:1"), register("b-ready", "10.0.0.2:1")
		older, away, without = register("c-older", "10.0.0.3:1"), register("d-away", "10.0.0.4:1"), register("e-none", "10.0.0.5:1")
		keeps(ready, "2.0", "1.0", "op-1")
		keeps(second, "2.0", "1.0", "op-1")
		nats.scriptReply(messaging.SubjectNodeBackendList(older.ID), workerctl.BackendListReply{Backends: []workerctl.NodeBackendInfo{{Name: backend, Version: "2.0"}}})
		nats.scriptErr(messaging.SubjectNodeBackendList(away.ID), errors.New("timeout"))
		nats.scriptReply(messaging.SubjectNodeBackendList(without.ID), workerctl.BackendListReply{KeepsPrevious: true, Backends: []workerctl.NodeBackendInfo{{Name: backend, Version: "2.0"}}})
	})

	It("says for each node what it keeps, and why another cannot", func() {
		kept, err := mgr.PreviousBackends(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(kept).To(HaveLen(1))
		k := kept[0]
		Expect(k.Name).To(Equal(backend))
		Expect(k.Version).To(Equal("1.0"))
		Expect(k.ChangeID).To(Equal("op-1"))
		Expect(k.Size).To(BeEquivalentTo(20))
		Expect(k.Ready()).To(BeTrue())
		states := map[string]string{}
		for _, n := range k.Nodes {
			states[n.NodeName] = n.State
		}
		Expect(states).To(Equal(map[string]string{"a-ready": galleryop.KeptReady, "b-ready": galleryop.KeptReady,
			"c-older": galleryop.KeptOlderWorker, "d-away": galleryop.KeptUnreachable, "e-none": galleryop.KeptNone}))
	})

	It("rolls the ready nodes back, names each other one, and drops the updates that wait", func() {
		for _, n := range []*BackendNode{ready, second} {
			nats.scriptReply(messaging.SubjectNodeBackendPrevious(n.ID), workerctl.BackendUpgradeReply{Success: true})
		}
		Expect(db.Create(&PendingBackendOp{NodeID: away.ID, Backend: backend, Op: OpBackendUpgrade}).Error).To(Succeed())
		warnings, err := mgr.RollBackBackend(ctx, op())
		Expect(err).ToNot(HaveOccurred())
		Expect(warnings).To(ConsistOf(HavePrefix("c-older: not rolled back"), HavePrefix("d-away: not rolled back"), HavePrefix("e-none: not rolled back")))
		Expect(asked()).To(ConsistOf(messaging.SubjectNodeBackendPrevious(ready.ID), messaging.SubjectNodeBackendPrevious(second.ID)),
			"an older worker has no route for the verb, and is not asked")
		var waiting int64
		Expect(db.Model(&PendingBackendOp{}).Count(&waiting).Error).To(Succeed())
		Expect(waiting).To(BeZero())
	})

	It("fails with the node whose old build does not start", func() {
		nats.scriptReply(messaging.SubjectNodeBackendPrevious(ready.ID), workerctl.BackendUpgradeReply{Success: true})
		nats.scriptReply(messaging.SubjectNodeBackendPrevious(second.ID), workerctl.BackendUpgradeReply{Error: "no driver", Code: string(gallery.UpgradeFailureStart), RolledBack: true})
		warnings, err := mgr.RollBackBackend(ctx, op())
		Expect(err).To(MatchError(ContainSubstring("b-ready")))
		Expect(warnings).To(HaveLen(3))
	})

	It("deletes the kept builds, and names a node that did not answer", func() {
		for _, n := range []*BackendNode{ready, second} {
			nats.scriptReply(messaging.SubjectNodeBackendPrevious(n.ID), workerctl.BackendUpgradeReply{Success: true})
		}
		var left *galleryop.NodesAwayError
		Expect(errors.As(mgr.ForgetPreviousBackend(ctx, backend), &left)).To(BeTrue())
		Expect(left.Nodes).To(Equal([]string{"d-away"}))
		Expect(asked()).To(HaveLen(2))
	})

	It("asks nobody when no node keeps a build", func() {
		for _, n := range []*BackendNode{ready, second} {
			nats.scriptReply(messaging.SubjectNodeBackendList(n.ID), workerctl.BackendListReply{Backends: []workerctl.NodeBackendInfo{{Name: backend, Version: "2.0"}}})
		}
		kept, err := mgr.PreviousBackends(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(kept).To(BeEmpty())
		_, err = mgr.RollBackBackend(ctx, op())
		Expect(err).To(MatchError(gallery.ErrNoPreviousVersion))
		Expect(asked()).To(BeEmpty())
	})
})
