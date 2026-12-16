package backend_test

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Thread count sent to a node", func() {
	// loadOptions returns the load options the model router receives.
	loadOptions := func(cfg config.ModelConfig, detected bool) *pb.ModelOptions {
		var seen *pb.ModelOptions
		b := &failingTTSBackend{result: &pb.Result{Success: false}}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, opts *pb.ModelOptions, _ bool) (*model.Model, error) {
			seen = opts
			return model.NewModelWithClient(id, "test://threads", b), nil
		})
		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		appCfg.GeneratedContentDir = GinkgoT().TempDir()
		appCfg.Threads = 8
		appCfg.ThreadsAutoDetected = detected
		_, _, _ = backend.ModelTTS(context.Background(), "hello", "", "", "", nil, loader, appCfg, cfg)
		Expect(seen).NotTo(BeNil())
		return seen
	}
	defaulted := func() config.ModelConfig {
		cfg := config.ModelConfig{Name: identityModelName, Backend: "stub-backend"}
		cfg.SetDefaults(config.LoadOptionThreads(8))
		cfg.Model = identityModelFile
		return cfg
	}

	It("marks a thread count that nobody set", func() {
		opts := loadOptions(defaulted(), true)
		Expect(opts.Threads).To(BeEquivalentTo(8))
		Expect(opts.ThreadsManaged).To(BeTrue())
	})

	It("does not mark a thread count the operator set with --threads", func() {
		Expect(loadOptions(defaulted(), false).ThreadsManaged).To(BeFalse())
	})

	It("does not mark a thread count the model sets", func() {
		Expect(loadOptions(identityModelCfg(), true).ThreadsManaged).To(BeFalse())
	})
})
