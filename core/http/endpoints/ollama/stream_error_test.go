package ollama_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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

// A streamed /api/chat or /api/generate that fails must end with Ollama's
// {"error": ...} object, which clients raise, not a bare done chunk that
// reads as an empty reply.
var _ = Describe("Ollama streaming errors", func() {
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
				if tokenCallback != nil {
					tokenCallback("partial", backend.TokenUsage{})
				}
				return backend.LLMResponse{}, errors.New("backend crashed")
			}, nil
		}
	})

	run := func(path string, req any, handler echo.HandlerFunc) []map[string]any {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", path, nil)
		c := echo.New().NewContext(request, recorder)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, req)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		Expect(handler(c)).To(Succeed())

		var lines []map[string]any
		scanner := bufio.NewScanner(strings.NewReader(recorder.Body.String()))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var obj map[string]any
			Expect(json.Unmarshal([]byte(line), &obj)).To(Succeed())
			lines = append(lines, obj)
		}
		return lines
	}

	expectErrorLast := func(lines []map[string]any) {
		Expect(lines).NotTo(BeEmpty())
		last := lines[len(lines)-1]
		Expect(last).To(HaveKey("error"))
		Expect(last["error"]).To(ContainSubstring("backend crashed"))
	}

	It("ends a failed chat stream with an error object", func() {
		stream := true
		req := &schema.OllamaChatRequest{
			Model:    "test-model",
			Messages: []schema.OllamaMessage{{Role: "user", Content: "Say hi"}},
			Stream:   &stream,
		}
		req.Context = context.Background()
		handler := ollama.ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())
		expectErrorLast(run("/api/chat", req, handler))
	})

	It("ends a failed generate stream with an error object", func() {
		stream := true
		req := &schema.OllamaGenerateRequest{
			Model:  "test-model",
			Prompt: "Say hi",
			Stream: &stream,
		}
		req.Ctx = context.Background()
		handler := ollama.GenerateEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig())
		expectErrorLast(run("/api/generate", req, handler))
	})
})
