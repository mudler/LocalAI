package modeladmin

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"github.com/mudler/LocalAI/pkg/system"
)

// requestDuringPreload runs onEnsure while the preload of an edit is in
// progress, which is when a chat that is still going sends its next request.
type requestDuringPreload struct{ onEnsure func() }

func (r *requestDuringPreload) Ensure(_ context.Context, _ string, spec modelartifacts.Spec) (modelartifacts.Result, error) {
	r.onEnsure()
	return modelartifacts.Result{Spec: spec}, nil
}

// noReplicaCleanup stands in for the worker calls: these specs load no replica.
type noReplicaCleanup struct{}

func (noReplicaCleanup) Cleanup(context.Context, []nodes.NodeModel, bool) int { return 0 }

// An edit downloads and verifies model files before it publishes the new
// revision, and that can take minutes. A request in that time must carry the
// revision the controller holds, or the router rejects it as stale.
var _ = Describe("Requests for a model while its config is edited", func() {
	const artifacts = "artifacts:\n  - name: model\n    target: model\n    source: {type: huggingface, repo: owner/repo}\n"

	var (
		ctx          context.Context
		dir          string
		svc          *ConfigService
		registry     *nodes.NodeRegistry
		materializer *requestDuringPreload
	)

	// request does what the router does first with the revision of a request.
	request := func() error {
		cfg, err := svc.Loader.LoadModelConfigFileByNameDefaultOptions("chat", svc.AppConfig)
		if err != nil {
			return err
		}
		return registry.EstablishModelConfigRevision(ctx, "chat", cfg.PersistedConfigRevision())
	}

	BeforeEach(func() {
		ctx = context.Background()
		dir = GinkgoT().TempDir()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "registry.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())

		materializer = &requestDuringPreload{onEnsure: func() {}}
		appConfig := &config.ApplicationConfig{SystemState: &system.SystemState{Model: system.Model{ModelsPath: dir}}}
		loader := config.NewModelConfigLoader(dir, config.WithArtifactMaterializer(materializer))
		svc = NewConfigService(loader, appConfig, NewDistributedModelRevisionLifecycle(registry, noReplicaCleanup{}))

		Expect(os.WriteFile(filepath.Join(dir, "chat.yaml"), []byte("name: chat\nbackend: llama-cpp\ncontext_size: 4096\n"+artifacts), 0o644)).To(Succeed())
		Expect(loader.LoadModelConfigsFromPath(dir, appConfig.ToConfigLoaderOptions()...)).To(Succeed())
		Expect(request()).To(Succeed(), "precondition: the chat works before the edit")
	})

	expectRequestsServed := func(edit func() error) {
		// Another frontend compares its configs with the shared directory from
		// time to time, and publishes what it finds there.
		peer := config.NewModelConfigLoader(dir)
		Expect(peer.LoadModelConfigsFromPath(dir, svc.AppConfig.ToConfigLoaderOptions()...)).To(Succeed())
		peerResync := NewDirectoryResync(peer, dir, svc.Lifecycle)

		var during []error
		materializer.onEnsure = func() {
			during = append(during, peerResync.Resync(ctx, false), request())
		}
		Expect(edit()).To(Succeed())
		Expect(during).ToNot(BeEmpty(), "precondition: a request ran during the preload")
		Expect(during).To(HaveEach(Succeed()))

		Expect(request()).To(Succeed(), "the next request after the edit")
		cfg, ok := svc.Loader.GetModelConfig("chat")
		Expect(ok).To(BeTrue())
		Expect(cfg.ContextSize).To(HaveValue(Equal(8192)))
	}

	It("serves them during EditYAML and moves to the new config after it", func() {
		expectRequestsServed(func() error {
			_, err := svc.EditYAML(ctx, "chat", []byte("name: chat\nbackend: llama-cpp\ncontext_size: 8192\n"+artifacts))
			return err
		})
	})

	It("serves them during PatchConfig and moves to the new config after it", func() {
		expectRequestsServed(func() error {
			_, err := svc.PatchConfig(ctx, "chat", map[string]any{"context_size": 8192})
			return err
		})
	})

	It("serves them after an edit of another model, when the file of this one also changed on disk", func() {
		Expect(os.WriteFile(filepath.Join(dir, "other.yaml"), []byte("name: other\nbackend: llama-cpp\n"), 0o644)).To(Succeed())
		Expect(svc.Loader.LoadModelConfigsFromPath(dir, svc.AppConfig.ToConfigLoaderOptions()...)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "chat.yaml"), []byte("name: chat\nbackend: llama-cpp\ncontext_size: 2048\n"), 0o644)).To(Succeed())

		_, err := svc.PatchConfig(ctx, "other", map[string]any{"context_size": 8192})
		Expect(err).ToNot(HaveOccurred())
		Expect(request()).To(Succeed())

		By("publishing the change on disk with the next resync pass")
		Expect(NewDirectoryResync(svc.Loader, dir, svc.Lifecycle).Resync(ctx, false)).To(Succeed())
		Expect(request()).To(Succeed())
		cfg, _ := svc.Loader.GetModelConfig("chat")
		Expect(cfg.ContextSize).To(HaveValue(Equal(2048)))
	})
})
