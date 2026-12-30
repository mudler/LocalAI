package application

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("The model config changes of the assistant", func() {
	It("use the lifecycle of the cluster, which starts after the assistant is built", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(state), config.WithDynamicConfigDir(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)

		Expect(app.assistantClient.ModelRevisionLifecycle()).To(BeAssignableToTypeOf(singleMachineRevisions{}))

		app.distributed = &DistributedServices{Registry: &nodes.NodeRegistry{}, ModelCleanup: &nodes.ModelCleanupService{}}
		defer func() { app.distributed = nil }()
		Expect(app.assistantClient.ModelRevisionLifecycle()).To(BeAssignableToTypeOf(&modeladmin.DistributedModelRevisionLifecycle{}))
	})

	It("reach the registry of a worker pool that is built later", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "chat.yaml"), []byte("name: chat\nbackend: llama-cpp\ncontext_size: 4096\n"), 0o600)).To(Succeed())
		state, err := system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(state), config.WithDynamicConfigDir(GinkgoT().TempDir()),
			config.WithDataPath(filepath.Join(GinkgoT().TempDir(), "data")), config.WithAcceptWorkersAuto)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)

		pool, err := app.EnsureWorkers()
		Expect(err).ToNot(HaveOccurred())
		request := func() error {
			revision, err := app.ModelConfigLoader().RevisionFor("chat", app.ApplicationConfig())
			Expect(err).ToNot(HaveOccurred())
			return pool.Registry.EstablishModelConfigRevision(ctx, "chat", revision)
		}
		Expect(request()).To(Succeed(), "precondition: the chat works before the change")

		Expect(app.assistantClient.EditModelConfig(ctx, "chat", map[string]any{"context_size": 8192})).To(Succeed())
		Expect(request()).To(Succeed())
		Expect(app.assistantClient.ToggleModelState(ctx, "chat", modeladmin.ActionDisable)).To(Succeed())
		Expect(request()).To(Succeed())
	})
})
