package localai_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/endpoints/elevenlabs"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/endpoints/openai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	grpcLib "google.golang.org/grpc"
)

// paramsRecorder keeps the params that reach a backend. calls counts every
// request, so a spec can tell that a refused one did not get there.
type paramsRecorder struct {
	grpc.Backend
	calls  int
	params map[string]string
	prompt string
}

func (b *paramsRecorder) record(params map[string]string) {
	b.calls++
	b.params = params
}
func (b *paramsRecorder) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *paramsRecorder) IsBusy() bool                              { return false }
func (b *paramsRecorder) GenerateVideo(_ context.Context, r *proto.GenerateVideoRequest, _ ...grpcLib.CallOption) (*proto.Result, error) {
	b.record(r.Params)
	b.prompt = r.Prompt
	return &proto.Result{Success: true}, nil
}
func (b *paramsRecorder) GenerateImage(_ context.Context, r *proto.GenerateImageRequest, _ ...grpcLib.CallOption) (*proto.Result, error) {
	b.record(nil)
	b.prompt = r.PositivePrompt
	return &proto.Result{Success: true}, nil
}
func (b *paramsRecorder) TTS(_ context.Context, r *proto.TTSRequest, _ ...grpcLib.CallOption) (*proto.Result, error) {
	b.record(r.Params)
	return &proto.Result{Success: true}, os.WriteFile(r.Dst, voiceProfileWAV(1e9), 0o600)
}
func (b *paramsRecorder) TTSStream(_ context.Context, r *proto.TTSRequest, _ func(*proto.Reply), _ ...grpcLib.CallOption) error {
	b.record(r.Params)
	return nil
}
func (b *paramsRecorder) SoundGeneration(_ context.Context, r *proto.SoundGenerationRequest, _ ...grpcLib.CallOption) (*proto.Result, error) {
	b.record(r.Params)
	return &proto.Result{Success: true}, os.WriteFile(r.Dst, voiceProfileWAV(1e9), 0o600)
}
func (b *paramsRecorder) AudioTransform(_ context.Context, r *proto.AudioTransformRequest, _ ...grpcLib.CallOption) (*proto.AudioTransformResult, error) {
	b.record(r.Params)
	return &proto.AudioTransformResult{Dst: r.Dst}, os.WriteFile(r.Dst, voiceProfileWAV(1e9), 0o600)
}

var _ = Describe("Request values that name files", func() {
	var (
		rec       *paramsRecorder
		cfg       *config.ModelConfig
		ml        *model.ModelLoader
		appConfig *config.ApplicationConfig
		role      string
	)
	BeforeEach(func() {
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		appConfig = config.NewApplicationConfig(config.WithSystemState(state))
		appConfig.GeneratedContentDir = GinkgoT().TempDir()
		Expect(os.MkdirAll(filepath.Join(appConfig.GeneratedContentDir, "images"), 0o750)).To(Succeed())
		rec = &paramsRecorder{}
		role = auth.RoleUser
		cfg = &config.ModelConfig{Name: "m", Backend: "stub"}
		cfg.SetDefaults()
		cfg.Model = "weights"
		ml = model.NewModelLoader(state)
		ml.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *proto.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://recorder", rec), nil
		})
	})

	handle := func(h echo.HandlerFunc, req *http.Request, input any) error {
		c := echo.New().NewContext(req, httptest.NewRecorder())
		if req.Header.Get("Content-Type") == "application/json" {
			Expect(c.Bind(input)).To(Succeed())
		}
		c.Set("auth_user", &auth.User{ID: "u", Role: role})
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return h(c)
	}
	call := func(h echo.HandlerFunc, body string, input any) error {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return handle(h, req, input)
	}
	transform := func(key, value string) error {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		Expect(w.WriteField("params["+key+"]", value)).To(Succeed())
		f, err := w.CreateFormFile("audio", "a.wav")
		Expect(err).NotTo(HaveOccurred())
		_, err = f.Write(voiceProfileWAV(1e9))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Close()).To(Succeed())
		cfg.Backend = "audio-cpp" // it takes the upload as it is, without ffmpeg
		req := httptest.NewRequest(http.MethodPost, "/", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		return handle(AudioTransformEndpoint(nil, ml, appConfig), req,
			&schema.AudioTransformRequest{BasicModelRequest: schema.BasicModelRequest{Model: "m"}})
	}
	send := map[string]func(params string) error{
		"video": func(p string) error {
			return call(VideoEndpoint(nil, ml, appConfig), `{"model":"m","prompt":"x","params":`+p+`}`, &schema.VideoRequest{})
		},
		"speech": func(p string) error {
			return call(TTSEndpoint(nil, ml, appConfig, nil), `{"model":"m","input":"hi","params":`+p+`}`, &schema.TTSRequest{})
		},
		"streamed speech": func(p string) error {
			return call(TTSEndpoint(nil, ml, appConfig, nil), `{"model":"m","input":"hi","stream":true,"params":`+p+`}`, &schema.TTSRequest{})
		},
		"sound": func(p string) error {
			return call(elevenlabs.SoundGenerationEndpoint(config.NewModelConfigLoader(""), ml, appConfig, nil, nil),
				`{"model_id":"m","text":"x","params":`+p+`}`, &schema.ElevenLabsSoundGenerationRequest{})
		},
	}
	refused := func(err error) {
		GinkgoHelper()
		var he *echo.HTTPError
		Expect(err).To(BeAssignableToTypeOf(he))
		Expect(err.(*echo.HTTPError).Code).To(Equal(http.StatusBadRequest))
		Expect(rec.calls).To(BeZero())
	}

	DescribeTable("refuses file params and keeps the others",
		func(endpoint string) {
			for _, params := range []string{
				`{"ref_image":"/srv/a.png"}`, `{"audio_prompt_path":"a.wav"}`, `{"abc_file":"a"}`,
				`{"multi_reference_cond":"[]"}`, `{"codes_dump_file":"a"}`, `{"text_encoder_repo":"org/x"}`,
				`{"other":"/srv/a"}`, `{"other":"../a"}`,
			} {
				refused(send[endpoint](params))
			}
			Expect(send[endpoint](`{"seed":"7","cot":"off"}`)).To(Succeed())
			Expect(rec.params).To(HaveKeyWithValue("seed", "7"))
			Expect(rec.params).To(HaveKeyWithValue("cot", "off"))
		},
		Entry(nil, "video"), Entry(nil, "speech"), Entry(nil, "streamed speech"), Entry(nil, "sound"),
	)

	It("refuses them for an administrator too", func() {
		role = auth.RoleAdmin
		refused(send["speech"](`{"export_speaker_embedding_file":"a"}`))
	})

	It("checks the form fields of an audio transform", func() {
		refused(transform("voice_model_path", "a.pth"))
		refused(transform("other", "/srv/a"))
		Expect(transform("text", "either / or ..")).To(Succeed())
		Expect(rec.params).To(HaveKeyWithValue("text", "either / or .."))
	})

	It("refuses 3D params", func() {
		refused(call(Model3DEndpoint(nil, ml, appConfig), `{"model":"m","image":"eA==","params":{"mesh_file":"a"}}`, &schema.Model3DRequest{}))
		err := call(Model3DAnimationEndpoint(ml, appConfig), `{"model":"m","inputs":{"prompt":{"type":"text","data":"x"}},"params":{"mesh_file":"a"}}`,
			&schema.Model3DAnimationRequest{})
		refused(err)
		Expect(err).To(MatchError(backend.ErrInvalidRequestParam))
	})

	It("refuses prompt markers that name a file", func() {
		seed := 1
		cfg.Seed = &seed
		cfg.Backend = model.StableDiffusionGGMLBackend
		image := func(prompt string) error {
			cfg.PromptStrings = []string{prompt}
			return call(openai.ImageEndpoint(nil, ml, appConfig), `{"model":"m","size":"64x64"}`, &schema.OpenAIRequest{})
		}
		for _, prompt := range []string{"x <lora:/srv/a:1>", "x <lora:../a:1>", "x <image:a.png>", "x|<embedding:a.pt>"} {
			Expect(image(prompt)).To(MatchError(promptmarkers.ErrRefused), prompt)
		}
		Expect(call(VideoEndpoint(nil, ml, appConfig), `{"model":"m","prompt":"x <lora:/srv/a:1>"}`, &schema.VideoRequest{})).To(MatchError(promptmarkers.ErrRefused))
		Expect(rec.calls).To(BeZero())
		Expect(filepath.Glob(filepath.Join(appConfig.GeneratedContentDir, "images", "*"))).To(BeEmpty())

		Expect(image("x <lora:style:0.8>")).To(Succeed())
		Expect(rec.prompt).To(Equal("x <lora:style:0.8>"))
	})
})
