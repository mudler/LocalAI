package localai_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("TTS with no text", func() {
	var (
		rec       *paramsRecorder
		ml        *model.ModelLoader
		appConfig *config.ApplicationConfig
	)
	BeforeEach(func() {
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		appConfig = config.NewApplicationConfig(config.WithSystemState(state))
		appConfig.GeneratedContentDir = GinkgoT().TempDir()
		rec = &paramsRecorder{}
		ml = model.NewModelLoader(state)
		ml.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *proto.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://recorder", rec), nil
		})
	})

	speak := func(body string) error {
		cfg := &config.ModelConfig{Name: "m", Backend: "stub"}
		cfg.SetDefaults()
		cfg.Model = "weights"
		req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		input := &schema.TTSRequest{}
		Expect(c.Bind(input)).To(Succeed())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return TTSEndpoint(nil, ml, appConfig, nil)(c)
	}

	DescribeTable("answers 400 without calling the backend",
		func(body string) {
			err := speak(body)
			var he *echo.HTTPError
			Expect(err).To(BeAssignableToTypeOf(he))
			Expect(err.(*echo.HTTPError).Code).To(Equal(http.StatusBadRequest))
			Expect(rec.calls).To(BeZero())
		},
		Entry("missing input", `{"model":"m"}`),
		Entry("empty input", `{"model":"m","input":""}`),
		Entry("blank input", `{"model":"m","input":"  \n"}`),
		Entry("empty input, streamed", `{"model":"m","input":"","stream":true}`),
	)

	It("still speaks a non-empty input", func() {
		Expect(speak(`{"model":"m","input":"hi"}`)).To(Succeed())
		Expect(rec.calls).To(Equal(1))
	})
})
