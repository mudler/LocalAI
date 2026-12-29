package elevenlabs_test

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/elevenlabs"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the ElevenLabs TTS with no text", func() {
	DescribeTable("answers 400 without calling the backend",
		func(text string) {
			state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
			Expect(err).NotTo(HaveOccurred())
			app := config.NewApplicationConfig(config.WithSystemState(state))
			app.GeneratedContentDir = GinkgoT().TempDir()
			cfg := config.ModelConfig{Name: "tts", Backend: "kokoro"}
			cfg.Model = "weights"
			cfg.SetDefaults()

			backend := &languageTTSBackend{}
			ml := model.NewModelLoader(state)
			loaded := model.NewModelWithClient(cfg.ModelID(), "in-process", backend)
			loaded.MarkHealthy()
			_, err = ml.LoadModel(cfg.ModelID(), cfg.Model, func(_, _, _ string) (*model.Model, error) { return loaded, nil })
			Expect(err).NotTo(HaveOccurred())

			req := httptest.NewRequest(http.MethodPost, "/v1/text-to-speech/af_heart", strings.NewReader("{}"))
			c := echo.New().NewContext(req, httptest.NewRecorder())
			c.SetParamNames("voice-id")
			c.SetParamValues("af_heart")
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.ElevenLabsTTSRequest{ModelID: "tts", Text: text})
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &cfg)
			err = elevenlabs.TTSEndpoint(config.NewModelConfigLoader(""), ml, app)(c)

			var he *echo.HTTPError
			Expect(err).To(BeAssignableToTypeOf(he))
			Expect(err.(*echo.HTTPError).Code).To(Equal(http.StatusBadRequest))
			Expect(backend.requests).To(BeEmpty())
		},
		Entry("empty text", ""),
		Entry("blank text", " \t"),
	)
})
