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

type videoStepBackend struct {
	grpcPkg.Backend
	seen *pb.GenerateVideoRequest
}

func (*videoStepBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (*videoStepBackend) IsBusy() bool                              { return false }
func (b *videoStepBackend) GenerateVideo(_ context.Context, request *pb.GenerateVideoRequest, _ ...ggrpc.CallOption) (*pb.Result, error) {
	b.seen = request
	if err := os.WriteFile(request.Dst, []byte("mp4 fixture"), 0o600); err != nil {
		return nil, err
	}
	return &pb.Result{Success: true}, nil
}

var _ = Describe("video step", func() {
	// generate sends one /video request to a model whose YAML sets step: 30
	// and returns the step the backend was asked for.
	generate := func(step int32) int32 {
		state := &system.SystemState{}
		loader := model.NewModelLoader(state)
		fixture := &videoStepBackend{}
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://video", fixture), nil
		})
		cfg := &config.ModelConfig{Backend: "stablediffusion-ggml", Name: "ltx", Step: 30}
		cfg.SetDefaults()
		cfg.Model = "ltx.gguf"
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))
		appConfig.GeneratedContentDir = GinkgoT().TempDir()

		request := &schema.VideoRequest{BasicModelRequest: schema.BasicModelRequest{Model: "ltx"}, Prompt: "a cat", Step: step, ResponseFormat: "b64_json"}
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/video", nil), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, request)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		Expect(VideoEndpoint(nil, loader, appConfig)(c)).To(Succeed())

		Expect(fixture.seen).NotTo(BeNil())
		return fixture.seen.GetStep()
	}

	It("uses the step of the model config when the request sets none", func() {
		Expect(generate(0)).To(Equal(int32(30)))
	})

	It("lets the request step override the model config", func() {
		Expect(generate(8)).To(Equal(int32(8)))
	})
})
