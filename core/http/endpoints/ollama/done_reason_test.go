package ollama_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"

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

// Ollama reports done_reason "length" when generation stops at num_predict,
// like the "length" finish_reason of /v1/chat/completions and the
// "max_tokens" stop_reason of /v1/messages.
var _ = Describe("Ollama done_reason", func() {
	var completionTokens int

	BeforeEach(func() {
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			return func() (backend.LLMResponse, error) {
				usage := backend.TokenUsage{Prompt: 3, Completion: completionTokens}
				if tokenCallback != nil {
					tokenCallback("ok", usage)
				}
				return backend.LLMResponse{Response: "ok", Usage: usage}, nil
			}, nil
		}
	})

	newContext := func(path string, req any) (echo.Context, *httptest.ResponseRecorder) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", path, nil)
		c := echo.New().NewContext(request, recorder)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		return c, recorder
	}

	// lastDoneReason returns the done_reason of the final object, for both a
	// buffered JSON body and an NDJSON stream.
	lastDoneReason := func(body string) string {
		var reason string
		scanner := bufio.NewScanner(strings.NewReader(body))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var obj struct {
				Done       bool   `json:"done"`
				DoneReason string `json:"done_reason"`
			}
			Expect(json.Unmarshal([]byte(line), &obj)).To(Succeed())
			if obj.Done {
				reason = obj.DoneReason
			}
		}
		return reason
	}

	chat := func(stream bool, numPredict int) string {
		req := &schema.OllamaChatRequest{
			Model:    "test-model",
			Messages: []schema.OllamaMessage{{Role: "user", Content: "Say hi"}},
			Stream:   &stream,
			Options:  &schema.OllamaOptions{NumPredict: &numPredict},
		}
		c, recorder := newContext("/api/chat", req)
		req.Context = c.Request().Context()
		handler := ollama.ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())
		Expect(handler(c)).To(Succeed())
		Expect(recorder.Code).To(Equal(200))
		return lastDoneReason(recorder.Body.String())
	}

	generate := func(stream bool, numPredict int) string {
		req := &schema.OllamaGenerateRequest{
			Model:   "test-model",
			Prompt:  "Say hi",
			Stream:  &stream,
			Options: &schema.OllamaOptions{NumPredict: &numPredict},
		}
		c, recorder := newContext("/api/generate", req)
		req.Ctx = c.Request().Context()
		handler := ollama.GenerateEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())
		Expect(handler(c)).To(Succeed())
		Expect(recorder.Code).To(Equal(200))
		return lastDoneReason(recorder.Body.String())
	}

	DescribeTable("reports length when num_predict is used up",
		func(call func(bool, int) string, stream bool) {
			completionTokens = 4
			Expect(call(stream, 4)).To(Equal("length"))
		},
		Entry("chat, buffered", chat, false),
		Entry("chat, streaming", chat, true),
		Entry("generate, buffered", generate, false),
		Entry("generate, streaming", generate, true),
	)

	DescribeTable("reports stop when generation ends before num_predict",
		func(call func(bool, int) string, stream bool) {
			completionTokens = 2
			Expect(call(stream, 4)).To(Equal("stop"))
		},
		Entry("chat, buffered", chat, false),
		Entry("chat, streaming", chat, true),
		Entry("generate, buffered", generate, false),
		Entry("generate, streaming", generate, true),
	)
})
