package nodes_test

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// The approval of a node is a record of its own (approved_at). These specs
// hold the rule that every writer of the status keeps: a node with no
// approval is pending, whatever happens to its worker. They run on SQLite, so
// they need no container.
var _ = Describe("The approval record of a node", func() {
	var (
		ctx      context.Context
		db       *gorm.DB
		registry *nodes.NodeRegistry
	)

	BeforeEach(func() {
		ctx = context.Background()
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	register := func(name string, autoApprove bool) *nodes.BackendNode {
		GinkgoHelper()
		node := &nodes.BackendNode{Name: name, NodeType: nodes.NodeTypeBackend, Address: "10.0.0.1:50051"}
		Expect(registry.Register(ctx, node, autoApprove)).To(Succeed())
		return node
	}
	stored := func(id string) *nodes.BackendNode {
		GinkgoHelper()
		n, err := registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		return n
	}

	Describe("at registration", func() {
		It("records no approval for a node that an admin must approve", func() {
			n := stored(register("w1", false).ID)
			Expect(n.Status).To(Equal(nodes.StatusPending))
			Expect(n.ApprovedAt).To(BeNil())
			Expect(n.AwaitsApproval()).To(BeTrue())
		})

		It("records the approval of a node that is approved at once", func() {
			n := stored(register("w1", true).ID)
			Expect(n.Status).To(Equal(nodes.StatusHealthy))
			Expect(n.ApprovedAt).ToNot(BeNil())
			Expect(n.AwaitsApproval()).To(BeFalse())
		})

		It("keeps the approval when the node registers again, and its time", func() {
			id := register("w1", false).ID
			Expect(registry.ApproveNode(ctx, id)).To(Succeed())
			at := stored(id).ApprovedAt
			Expect(at).ToNot(BeNil())
			Expect(registry.MarkOffline(ctx, id)).To(Succeed())
			Expect(stored(id).Status).To(Equal(nodes.StatusOffline))

			again := register("w1", false)
			Expect(again.ID).To(Equal(id))
			Expect(again.Status).To(Equal(nodes.StatusHealthy))
			Expect(stored(id).ApprovedAt.Equal(*at)).To(BeTrue())
		})

		It("approves a waiting node when the frontend starts to approve at once", func() {
			id := register("w1", false).ID
			again := register("w1", true)
			Expect(again.Status).To(Equal(nodes.StatusHealthy))
			Expect(stored(id).ApprovedAt).ToNot(BeNil())
		})
	})

	// The approval goes with the credential of the node, which the registry
	// does not check: the caller says whether it saw it.
	Describe("a registration under the name of an approved node", func() {
		var id string
		BeforeEach(func() {
			id = register("w1", false).ID
			Expect(registry.ApproveNode(ctx, id)).To(Succeed())
		})
		newHolder := func(autoApprove bool) *nodes.BackendNode {
			GinkgoHelper()
			node := &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeBackend, Address: "10.0.0.9:50051"}
			Expect(registry.RegisterNewHolder(ctx, node, autoApprove)).To(Succeed())
			return node
		}

		It("keeps the row and makes a new holder wait for approval", func() {
			Expect(registry.SetNodeModel(ctx, id, "a-model", 0, "loaded", "10.0.0.1:9001", 0)).To(Succeed())
			n := newHolder(false)
			Expect(n.ID).To(Equal(id))
			Expect(n.Status).To(Equal(nodes.StatusPending))
			Expect(stored(id).Status).To(Equal(nodes.StatusPending))
			Expect(stored(id).ApprovedAt).To(BeNil())
			// Nothing of the node before is left to route to.
			models, err := registry.GetNodeModels(ctx, id)
			Expect(err).ToNot(HaveOccurred())
			Expect(models).To(BeEmpty())
			// The new holder stays there when it registers again as itself.
			Expect(register("w1", false).Status).To(Equal(nodes.StatusPending))
		})

		It("reports a new holder, and only one, before it takes the row", func() {
			var told []string
			var refuse error
			registry.SetNewHolderHook(func(_ context.Context, nodeID string) error {
				told = append(told, nodeID)
				return refuse
			})
			register("w1", false)
			register("w2", false)
			Expect(registry.RegisterNewHolder(ctx, &nodes.BackendNode{Name: "w3", NodeType: nodes.NodeTypeBackend}, false)).To(Succeed())
			Expect(told).To(BeEmpty())
			newHolder(false)
			Expect(told).To(Equal([]string{id}))
			refuse = errors.New("no database")
			node := &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeBackend, Address: "10.0.0.10:50051"}
			Expect(registry.RegisterNewHolder(ctx, node, true)).To(MatchError(refuse))
			Expect(stored(id).Address).To(Equal("10.0.0.9:50051"))
		})

		It("approves a new holder at once when the registration says so", func() {
			Expect(newHolder(true).Status).To(Equal(nodes.StatusHealthy))
			Expect(stored(id).ApprovedAt).ToNot(BeNil())
		})

		It("makes a node that changes its type wait for approval", func() {
			agent := &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeAgent}
			Expect(registry.Register(ctx, agent, false)).To(Succeed())
			Expect(agent.Status).To(Equal(nodes.StatusPending))
			Expect(stored(id).ApprovedAt).To(BeNil())
		})

		It("reads an empty type as a backend node", func() {
			same := &nodes.BackendNode{Name: "w1", Address: "10.0.0.1:50051"}
			Expect(registry.Register(ctx, same, false)).To(Succeed())
			Expect(same.Status).To(Equal(nodes.StatusHealthy))
		})
	})

	Describe("a node that waits for approval", func() {
		var id string
		BeforeEach(func() { id = register("w1", false).ID })

		pending := func() {
			GinkgoHelper()
			n := stored(id)
			Expect(n.Status).To(Equal(nodes.StatusPending))
			Expect(n.ApprovedAt).To(BeNil())
		}

		It("stays pending when its worker stops, and when it registers again", func() {
			Expect(registry.MarkOffline(ctx, id)).To(Succeed())
			pending()
			Expect(register("w1", false).Status).To(Equal(nodes.StatusPending))
			pending()
		})

		It("is not made healthy, and says why", func() {
			Expect(registry.MarkHealthy(ctx, id)).To(MatchError(nodes.ErrNodeNotApproved))
			pending()
		})

		It("stays pending when it is marked unhealthy", func() {
			Expect(registry.MarkUnhealthy(ctx, id)).To(Succeed())
			pending()
		})

		It("does not drain and does not resume", func() {
			_, err := registry.DrainNode(ctx, id, nodes.DrainOptions{})
			Expect(err).To(MatchError(nodes.ErrNodeStatusConflict))
			Expect(registry.MarkDraining(ctx, id)).To(MatchError(nodes.ErrNodeStatusConflict))
			Expect(registry.ResumeNode(ctx, id)).ToNot(Succeed())
			pending()
		})

		It("stays pending through heartbeats", func() {
			Expect(registry.Heartbeat(ctx, id, &nodes.HeartbeatUpdate{})).To(Succeed())
			pending()
		})

		It("is approved once", func() {
			Expect(registry.ApproveNode(ctx, id)).To(Succeed())
			n := stored(id)
			Expect(n.Status).To(Equal(nodes.StatusHealthy))
			Expect(n.ApprovedAt).ToNot(BeNil())
			Expect(registry.ApproveNode(ctx, id)).ToNot(Succeed())
		})

		It("reports a node that does not exist as such", func() {
			Expect(registry.MarkHealthy(ctx, "no-such-node")).To(MatchError(ContainSubstring("not found")))
			Expect(registry.MarkOffline(ctx, "no-such-node")).To(MatchError(ContainSubstring("not found")))
		})
	})

	// A database of an earlier version has the status and no approval record.
	// before writes such a row, and restart opens the registry again, which is
	// what an upgraded frontend does.
	Describe("on a database of an earlier version", func() {
		before := func(name, status string) string {
			GinkgoHelper()
			id := register(name, true).ID
			Expect(db.Model(&nodes.BackendNode{}).Where("id = ?", id).
				Updates(map[string]any{"status": status, "approved_at": nil}).Error).To(Succeed())
			return id
		}
		restart := func() {
			GinkgoHelper()
			var err error
			registry, err = nodes.NewNodeRegistry(db)
			Expect(err).ToNot(HaveOccurred())
		}

		DescribeTable("keeps a node that serves",
			func(status string) {
				id := before("w1", status)
				restart()
				n := stored(id)
				Expect(n.Status).To(Equal(status))
				Expect(n.ApprovedAt).ToNot(BeNil())
			},
			Entry("healthy", nodes.StatusHealthy),
			Entry("unhealthy", nodes.StatusUnhealthy),
			Entry("draining", nodes.StatusDraining),
		)

		It("keeps a pending node waiting", func() {
			id := before("w1", nodes.StatusPending)
			restart()
			Expect(stored(id).ApprovedAt).To(BeNil())
			Expect(stored(id).Status).To(Equal(nodes.StatusPending))
		})

		It("makes an offline node with no sign of an earlier approval wait for one", func() {
			id := before("w1", nodes.StatusOffline)
			restart()
			n := stored(id)
			Expect(n.Status).To(Equal(nodes.StatusPending))
			Expect(n.ApprovedAt).To(BeNil())
			// Registering again does not let it in.
			Expect(register("w1", false).Status).To(Equal(nodes.StatusPending))
			// A frontend that approves at once does.
			Expect(register("w1", true).Status).To(Equal(nodes.StatusHealthy))
		})

		It("keeps an offline node that models were staged to", func() {
			id := before("w1", nodes.StatusOffline)
			Expect(registry.RecordStagedFiles(ctx, id, "a-model", []string{"a-model/weights.gguf"})).To(Succeed())
			restart()
			n := stored(id)
			Expect(n.Status).To(Equal(nodes.StatusOffline))
			Expect(n.ApprovedAt).ToNot(BeNil())
			Expect(register("w1", false).Status).To(Equal(nodes.StatusHealthy))
		})

		It("keeps an offline node that joined with a join token that approves at once", func() {
			tokens, err := cluster.NewJoinTokenStore(db)
			Expect(err).ToNot(HaveOccurred())
			_, auto, err := tokens.Mint(ctx, cluster.JoinTokenRequest{AutoApprove: true, CreatedBy: "spec"})
			Expect(err).ToNot(HaveOccurred())
			_, manual, err := tokens.Mint(ctx, cluster.JoinTokenRequest{CreatedBy: "spec"})
			Expect(err).ToNot(HaveOccurred())

			kept, held := before("w-auto", nodes.StatusOffline), before("w-manual", nodes.StatusOffline)
			Expect(registry.SetNodeCredential(ctx, kept, "hash", auto.ID, "")).To(Succeed())
			Expect(registry.SetNodeCredential(ctx, held, "hash", manual.ID, "")).To(Succeed())
			restart()
			Expect(stored(kept).ApprovedAt).ToNot(BeNil())
			Expect(stored(kept).Status).To(Equal(nodes.StatusOffline))
			Expect(stored(held).ApprovedAt).To(BeNil())
			Expect(stored(held).Status).To(Equal(nodes.StatusPending))
		})

		It("keeps an offline node that requests were measured on", func() {
			_, err := hosthistory.NewStore(ctx, db)
			Expect(err).ToNot(HaveOccurred())
			kept, held := before("w-served", nodes.StatusOffline), before("w-idle", nodes.StatusOffline)
			day := time.Now().Truncate(24 * time.Hour).Unix()
			Expect(db.Exec("INSERT INTO worker_history_days (node_id, start, requests) VALUES (?, ?, ?)", kept, day, 3).Error).To(Succeed())
			// Seen by its heartbeats only: no request was sent to it.
			Expect(db.Exec("INSERT INTO worker_history_days (node_id, start, requests) VALUES (?, ?, ?)", held, day, 0).Error).To(Succeed())
			restart()
			Expect(stored(kept).ApprovedAt).ToNot(BeNil())
			Expect(stored(held).ApprovedAt).To(BeNil())
			Expect(stored(held).Status).To(Equal(nodes.StatusPending))
		})

		It("changes nothing at the next start", func() {
			approved, waiting := before("w1", nodes.StatusHealthy), before("w2", nodes.StatusPending)
			restart()
			at := stored(approved).ApprovedAt
			Expect(registry.MarkOffline(ctx, approved)).To(Succeed())
			restart()
			Expect(stored(approved).Status).To(Equal(nodes.StatusOffline))
			Expect(stored(approved).ApprovedAt.Equal(*at)).To(BeTrue())
			Expect(stored(waiting).ApprovedAt).To(BeNil())
		})
	})
})
