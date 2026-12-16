package nodes

import (
	"context"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/testutil"
)

var _ = Describe("Replica memory fit report", func() {
	It("is written by one frontend and read by another, and cleared by a reload without one", func(ctx SpecContext) {
		if runtime.GOOS == "darwin" {
			Skip("testcontainers requires Docker, not available on macOS CI")
		}
		db := testutil.SetupTestDB()
		a, err := NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		b, err := NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())

		node := &BackendNode{Name: "fit-worker", NodeType: NodeTypeBackend, Address: "10.0.0.1:50051"}
		Expect(a.Register(context.Background(), node, true)).To(Succeed())
		Expect(a.SetNodeModel(ctx, node.ID, "moe", 0, "loaded", "10.0.0.1:50100", 0)).To(Succeed())

		report := []byte(`{"status":"adjusted","gpu_layers":41,"total_layers":41,"expert_host_layers":10}`)
		Expect(a.SetReplicaFitReport(ctx, node.ID, "moe", 0, report)).To(Succeed())

		loaded, err := b.ListAllLoadedModels(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(loaded).To(HaveLen(1))
		Expect(loaded[0].MemoryFit).To(MatchJSON(report))

		// A state change keeps the report: it is not in the columns that
		// SetNodeModel assigns.
		Expect(b.SetNodeModel(ctx, node.ID, "moe", 0, "loaded", "10.0.0.1:50100", 1)).To(Succeed())
		loaded, err = a.ListAllLoadedModels(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(loaded[0].MemoryFit).To(MatchJSON(report))

		Expect(b.SetReplicaFitReport(ctx, node.ID, "moe", 0, nil)).To(Succeed())
		loaded, err = a.ListAllLoadedModels(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(loaded[0].MemoryFit).To(BeEmpty())

		// The engine defaults report sits next to it and works the same way.
		defaults := []byte(`{"devices":[{"name":"NVIDIA GB10","backend":"CUDA","memory":"shared"}],"switches":[]}`)
		Expect(a.SetReplicaEngineDefaults(ctx, node.ID, "moe", 0, defaults)).To(Succeed())
		loaded, err = b.ListAllLoadedModels(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(loaded[0].EngineDefaults).To(MatchJSON(defaults))
		Expect(b.SetReplicaEngineDefaults(ctx, node.ID, "moe", 0, nil)).To(Succeed())
		loaded, err = a.ListAllLoadedModels(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(loaded[0].EngineDefaults).To(BeEmpty())
	})
})
