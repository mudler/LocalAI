package application

import (
	"context"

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

		Expect(app.assistantClient.ModelRevisionLifecycle()).To(BeAssignableToTypeOf(&modeladmin.LocalModelRevisionLifecycle{}))

		app.distributed = &DistributedServices{Registry: &nodes.NodeRegistry{}, ModelCleanup: &nodes.ModelCleanupService{}}
		defer func() { app.distributed = nil }()
		Expect(app.assistantClient.ModelRevisionLifecycle()).To(BeAssignableToTypeOf(&modeladmin.DistributedModelRevisionLifecycle{}))
	})
})
