package ollama

import (
	"fmt"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// EmbedEndpoint handles Ollama-compatible /api/embed requests
func EmbedEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return embedEndpoint(ml, appConfig, false)
}

// EmbeddingsEndpoint handles Ollama's older /api/embeddings requests. Ollama
// answers those with the vector of the one prompt under `embedding`, which is
// what its clients read there, rather than with an `embeddings` list.
func EmbeddingsEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return embedEndpoint(ml, appConfig, true)
}

func embedEndpoint(ml *model.ModelLoader, appConfig *config.ApplicationConfig, single bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OllamaEmbedRequest)
		if !ok || input.Model == "" {
			return ollamaError(c, 400, "model is required")
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return ollamaError(c, 400, "model configuration not found")
		}

		startTime := time.Now()
		inputStrings := input.GetInputStrings()
		if len(inputStrings) == 0 {
			return ollamaError(c, 400, "input is required")
		}

		var allEmbeddings [][]float32
		promptEvalCount := 0

		for _, s := range inputStrings {
			embedFn, err := backend.ModelEmbedding(c.Request().Context(), s, []int{}, ml, *cfg, appConfig)
			if err != nil {
				xlog.Error("Ollama embed failed", "error", err)
				return ollamaError(c, 500, fmt.Sprintf("embedding failed: %v", err))
			}

			embeddings, tokens, err := embedFn()
			if err != nil {
				xlog.Error("Ollama embed computation failed", "error", err)
				return ollamaError(c, 500, fmt.Sprintf("embedding computation failed: %v", err))
			}

			allEmbeddings = append(allEmbeddings, embeddings)
			// Some backends report no count; estimate so the client still gets one.
			if tokens == 0 {
				tokens = len(s) / 4
			}
			promptEvalCount += tokens
		}

		totalDuration := time.Since(startTime)

		resp := schema.OllamaEmbedResponse{
			Model:           input.Model,
			Embeddings:      allEmbeddings,
			TotalDuration:   totalDuration.Nanoseconds(),
			PromptEvalCount: promptEvalCount,
		}
		if single {
			resp.Embedding = allEmbeddings[0]
		}

		middleware.StampUsage(c, input.Model, promptEvalCount, 0)

		return c.JSON(200, resp)
	}
}
