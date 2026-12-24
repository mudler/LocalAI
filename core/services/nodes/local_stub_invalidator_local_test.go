package nodes

import (
	"context"
	"path/filepath"

	process "github.com/mudler/go-processmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// With local_inference set to auto a frontend can run a model itself. Its
// store entry then holds a process, and is not a stub of a worker replica.
// These specs run on SQLite and need no container.
var _ = Describe("LocalStubInvalidator and a model that this frontend runs", func() {
	var (
		ctx      context.Context
		registry *NodeRegistry
		local    *model.InMemoryModelStore
		worker   *BackendNode
	)

	BeforeEach(func() {
		ctx = context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"),
			&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		registry, err = NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		local = model.NewInMemoryModelStore()
		worker = &BackendNode{Name: "worker", NodeType: NodeTypeBackend, Address: "10.0.0.1:50051"}
		Expect(registry.Register(ctx, worker, true)).To(Succeed())
		Expect(registry.SetNodeModel(ctx, worker.ID, "m", 0, "loaded", "10.0.0.1:12345", 0)).To(Succeed())
		registry.AddReplicaRemovedHook(NewLocalStubInvalidator(registry, NewDistributedModelStore(local, registry)))
	})

	It("keeps the entry of the local process when the last worker replica leaves", func() {
		// Never started: the invalidator only has to see that the entry has a process.
		own := model.NewModel("m", "127.0.0.1:40000", process.New(process.WithTemporaryStateDir()))
		local.Set("m", own)

		Expect(registry.RemoveNodeModel(ctx, worker.ID, "m", 0)).To(Succeed())

		kept, ok := local.Get("m")
		Expect(ok).To(BeTrue(), "dropping the entry leaves the process running with nothing that can stop it")
		Expect(kept).To(BeIdenticalTo(own))
	})

	It("still drops a stub when the last worker replica leaves", func() {
		local.Set("m", model.NewModel("m", "10.0.0.1:12345", nil))

		Expect(registry.RemoveNodeModel(ctx, worker.ID, "m", 0)).To(Succeed())

		_, ok := local.Get("m")
		Expect(ok).To(BeFalse())
	})
})
