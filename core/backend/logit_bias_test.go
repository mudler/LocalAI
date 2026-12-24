package backend_test

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"gopkg.in/yaml.v3"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("model config logit_bias reaches the backend", func() {
	var (
		rec    *priorityBackend
		loader *model.ModelLoader
		appCfg *config.ApplicationConfig
		cl     *config.ModelConfigLoader
		cfg    config.ModelConfig
	)

	BeforeEach(func() {
		rec = &priorityBackend{}
		loader = model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://logit-bias", rec), nil
		})
		appCfg = config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		cl = config.NewModelConfigLoader(GinkgoT().TempDir())
		cfg = identityModelCfg()
		// Unquoted token ids, as a user writes them in the model YAML.
		var fromYAML config.ModelConfig
		Expect(yaml.Unmarshal([]byte("parameters:\n  logit_bias:\n    100: -100\n    200: 5\n"), &fromYAML)).To(Succeed())
		cfg.LogitBias = fromYAML.LogitBias
	})

	infer := func(request map[string]float64) string {
		fn, err := backend.ModelInference(context.Background(), "hi", nil, nil, nil, nil, loader, &cfg, cl, appCfg, nil, "", "", nil, nil, request, nil)
		Expect(err).ToNot(HaveOccurred())
		_, err = fn()
		Expect(err).ToNot(HaveOccurred())
		return rec.predict.GetLogitBias()
	}

	It("applies the config value when the request has none", func() {
		Expect(infer(nil)).To(MatchJSON(`{"100":-100,"200":5}`))
	})

	It("merges the request value, which wins for the same token", func() {
		Expect(infer(map[string]float64{"100": 2, "300": -1})).To(MatchJSON(`{"100":2,"200":5,"300":-1}`))
	})

	It("leaves the config value unchanged after a request", func() {
		infer(map[string]float64{"100": 2, "300": -1})
		Expect(infer(nil)).To(MatchJSON(`{"100":-100,"200":5}`))
	})
})
