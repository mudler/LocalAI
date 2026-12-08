package backend_test

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/functions"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("request metadata on its way to the backend", func() {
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
			return model.NewModelWithClient(id, "test://metadata", rec), nil
		})
		appCfg = config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		cl = config.NewModelConfigLoader(GinkgoT().TempDir())
		cfg = identityModelCfg()
	})

	spoofed := map[string]string{
		"response_format":    `{"type":"text"}`,
		"llguidance_grammar": "client grammar",
		"custom":             "kept",
	}

	infer := func() map[string]string {
		fn, err := backend.ModelInference(context.Background(), "hi", nil, nil, nil, nil, loader, &cfg, cl, appCfg, nil, "", "", nil, nil, nil, spoofed)
		Expect(err).ToNot(HaveOccurred())
		_, err = fn()
		Expect(err).ToNot(HaveOccurred())
		return rec.predict.GetMetadata()
	}

	It("keeps the response_format and llguidance_grammar of the server", func() {
		g, err := cfg.SchemaGrammar(functions.JSONFunctionStructure{AnyOf: []functions.Item{{
			Type: "object", Properties: map[string]any{"a": map[string]any{"type": "string"}},
		}}})
		Expect(err).ToNot(HaveOccurred())
		cfg.Grammar = g
		cfg.ResponseFormatMap = map[string]any{"type": "json_object"}
		cfg.ResponseFormatGrammar = true

		md := infer()
		Expect(md).To(HaveKeyWithValue("response_format", `{"type":"json_object"}`))
		Expect(md["llguidance_grammar"]).To(HavePrefix("%llguidance {}"))
		Expect(md).To(HaveKeyWithValue("custom", "kept"))
	})

	It("does not take either key from the client when the server sets none", func() {
		md := infer()
		Expect(md).ToNot(HaveKey("response_format"))
		Expect(md).ToNot(HaveKey("llguidance_grammar"))
		Expect(md).To(HaveKeyWithValue("custom", "kept"))
	})
})
