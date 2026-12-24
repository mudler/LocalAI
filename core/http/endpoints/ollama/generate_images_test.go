package ollama_test

import (
	"context"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/ollama"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// /api/generate takes base64 images for multimodal models, like the
// messages of /api/chat do. They must reach the backend.
var _ = Describe("Ollama generate with images", func() {
	var gotImages []string

	BeforeEach(func() {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		gotImages = nil
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			gotImages = images
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					tokenCallback("ok", backend.TokenUsage{})
				}
				return backend.LLMResponse{Response: "ok"}, nil
			}, nil
		}
	})

	generate := func(req *schema.OllamaGenerateRequest) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/generate", nil)
		c := echo.New().NewContext(request, recorder)
		req.Model = "test-model"
		req.Ctx = request.Context()
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		handler := ollama.GenerateEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())
		Expect(handler(c)).To(Succeed())
		Expect(recorder.Code).To(Equal(200))
	}

	DescribeTable("passes the request images to the backend",
		func(stream bool) {
			generate(&schema.OllamaGenerateRequest{Prompt: "What is in this picture?", Images: []string{"aGVsbG8="}, Stream: &stream})
			Expect(gotImages).To(Equal([]string{"data:image/png;base64,aGVsbG8="}))
		},
		Entry("buffered", false),
		Entry("streaming", true),
	)

	It("sends no images when the request has none", func() {
		stream := false
		generate(&schema.OllamaGenerateRequest{Prompt: "Say hi", Stream: &stream})
		Expect(gotImages).To(BeEmpty())
	})
})
