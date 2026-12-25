package elevenlabs_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/elevenlabs"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	grpcLib "google.golang.org/grpc"
)

type languageTTSBackend struct {
	grpc.Backend
	requests []*pb.TTSRequest
}

func (b *languageTTSBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *languageTTSBackend) IsBusy() bool                              { return false }
func (b *languageTTSBackend) TTS(_ context.Context, req *pb.TTSRequest, _ ...grpcLib.CallOption) (*pb.Result, error) {
	b.requests = append(b.requests, req)
	return nil, errors.New("no audio in this test")
}

var _ = Describe("the ElevenLabs TTS language", func() {
	// speak sends one request to a model whose YAML sets language: es and
	// returns the language the backend was asked to speak.
	speak := func(languageCode string) string {
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		app := config.NewApplicationConfig(config.WithSystemState(state))
		app.GeneratedContentDir = GinkgoT().TempDir()
		cfg := config.ModelConfig{Name: "tts", Backend: "kokoro"}
		cfg.Language = "es"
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
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.ElevenLabsTTSRequest{ModelID: "tts", Text: "hola", LanguageCode: languageCode})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &cfg)
		_ = elevenlabs.TTSEndpoint(config.NewModelConfigLoader(""), ml, app)(c)

		Expect(backend.requests).To(HaveLen(1))
		return backend.requests[0].GetLanguage()
	}

	It("uses the language of the model config when the request names none", func() {
		Expect(speak("")).To(Equal("es"))
	})

	It("lets language_code override the language of the model config", func() {
		Expect(speak("fr")).To(Equal("fr"))
	})
})
