package localai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("video seconds", func() {
	// generate sends one /video request and returns what the backend was asked
	// for, nil when the route refused it.
	generate := func(seconds string, fps, numFrames int32) (*pb.GenerateVideoRequest, error) {
		state := &system.SystemState{}
		loader := model.NewModelLoader(state)
		fixture := &videoCFGScaleBackend{}
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://video", fixture), nil
		})
		cfg := &config.ModelConfig{Backend: "diffusers", Name: "wan"}
		cfg.SetDefaults()
		cfg.Model = "Wan-AI/Wan2.1-T2V-1.3B-Diffusers"
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))
		appConfig.GeneratedContentDir = GinkgoT().TempDir()

		request := &schema.VideoRequest{
			BasicModelRequest: schema.BasicModelRequest{Model: "wan"}, Prompt: "a cat",
			Seconds: seconds, FPS: fps, NumFrames: numFrames, ResponseFormat: "b64_json",
		}
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/video", nil), httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, request)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		err := VideoEndpoint(nil, loader, appConfig)(c)
		return fixture.seen, err
	}

	DescribeTable("the frames and the frame rate the backend gets",
		func(seconds string, fps, numFrames, wantFrames, wantFPS int32) {
			seen, err := generate(seconds, fps, numFrames)
			Expect(err).NotTo(HaveOccurred())
			Expect(seen.GetNumFrames()).To(Equal(wantFrames))
			Expect(seen.GetFps()).To(Equal(wantFPS))
		},
		Entry("seconds times fps", "5", int32(16), int32(0), int32(80), int32(16)),
		Entry("24 fps when the request has none", "5", int32(0), int32(0), int32(120), int32(24)),
		Entry("a fraction of a second", " 0.5 ", int32(24), int32(0), int32(12), int32(24)),
		Entry("at least one frame", "0.001", int32(24), int32(0), int32(1), int32(24)),
		Entry("num_frames wins", "5", int32(24), int32(17), int32(17), int32(24)),
		Entry("without seconds nothing changes", "", int32(0), int32(0), int32(0), int32(0)),
	)

	DescribeTable("a length that is not usable is refused before the backend runs",
		func(seconds string) {
			seen, err := generate(seconds, 24, 0)
			var httpErr *echo.HTTPError
			Expect(errors.As(err, &httpErr)).To(BeTrue())
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
			Expect(seen).To(BeNil())
		},
		Entry("not a number", "five"),
		Entry("zero", "0"),
		Entry("negative", "-1"),
		Entry("too long", "121"),
		Entry("NaN", "NaN"),
	)
})
