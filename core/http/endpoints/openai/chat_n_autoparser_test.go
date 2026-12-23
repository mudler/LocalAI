package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// When the C++ autoparser delivers the answer as chat deltas, each of the n
// completions carries its own deltas. The override must keep one choice per
// completion instead of replacing all of them with the last completion.
var _ = Describe("ChatEndpoint n > 1 with autoparser chat deltas", func() {
	var origInference modelInferenceFunc

	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	It("returns one choice per completion with that completion's content", func() {
		answers := []string{"first answer", "second answer", "third answer"}
		call := 0
		backend.ModelInferenceFunc = func(
			ctx context.Context, s string, messages schema.Messages,
			images, videos, audios []string,
			loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader,
			o *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool,
			tools, toolChoice string,
			logprobs, topLogprobs *int,
			logitBias map[string]float64,
			metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			return func() (backend.LLMResponse, error) {
				a := answers[call]
				call++
				return backend.LLMResponse{
					Response:   a,
					Usage:      backend.TokenUsage{Prompt: 5, Completion: 3},
					ChatDeltas: []*pb.ChatDelta{{Content: a}},
				}, nil
			}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)

		cfg := &config.ModelConfig{Name: "n-deltas", Backend: "llama-cpp"}
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: "n-deltas"},
				N:                 len(answers),
			},
			Messages: userMessages("hi"),
			Context:  ctx,
			Cancel:   cancel,
		}

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)).To(Succeed())

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Choices).To(HaveLen(len(answers)))
		for i, ch := range resp.Choices {
			Expect(ch.Index).To(Equal(i))
			Expect(ch.Message).NotTo(BeNil())
			Expect(ch.Message.Content).To(Equal(answers[i]))
		}
	})
})
