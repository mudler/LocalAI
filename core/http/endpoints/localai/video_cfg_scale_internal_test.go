package localai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

type videoCFGScaleBackend struct {
	grpcPkg.Backend
	seen *pb.GenerateVideoRequest
}

func (*videoCFGScaleBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (*videoCFGScaleBackend) IsBusy() bool                              { return false }
func (b *videoCFGScaleBackend) GenerateVideo(_ context.Context, request *pb.GenerateVideoRequest, _ ...ggrpc.CallOption) (*pb.Result, error) {
	b.seen = request
	if err := os.WriteFile(request.Dst, []byte("mp4 fixture"), 0o600); err != nil {
		return nil, err
	}
	return &pb.Result{Success: true}, nil
}

var _ = Describe("video cfg_scale", func() {
	// generate sends one /video request with the given cfg_scale to a model
	// whose YAML sets configCFGScale (0: not set) and returns the cfg_scale
	// the backend was asked for.
	generate := func(configCFGScale, cfgScale float32) float32 {
		state := &system.SystemState{}
		loader := model.NewModelLoader(state)
		fixture := &videoCFGScaleBackend{}
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://video", fixture), nil
		})
		cfg := &config.ModelConfig{Backend: "diffusers", Name: "wan"}
		cfg.CFGScale = configCFGScale
		cfg.SetDefaults()
		cfg.Model = "Wan-AI/Wan2.1-T2V-1.3B-Diffusers"
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))
		appConfig.GeneratedContentDir = GinkgoT().TempDir()

		request := &schema.VideoRequest{BasicModelRequest: schema.BasicModelRequest{Model: "wan"}, Prompt: "a cat", CFGScale: cfgScale, ResponseFormat: "b64_json"}
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/video", nil), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, request)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(VideoEndpoint(nil, loader, appConfig)(c)).To(Succeed())

		Expect(fixture.seen).NotTo(BeNil())
		return fixture.seen.GetCfgScale()
	}

	It("uses the cfg_scale of the model config when the request sets none", func() {
		Expect(generate(6, 0)).To(Equal(float32(6)))
	})

	It("leaves cfg_scale unset when neither the request nor the config sets one", func() {
		Expect(generate(0, 0)).To(Equal(float32(0)))
	})

	It("lets the request cfg_scale override the model config", func() {
		Expect(generate(6, 3.5)).To(Equal(float32(3.5)))
	})
})
