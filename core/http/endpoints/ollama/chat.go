package ollama

import (
	"fmt"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	openaiEndpoint "github.com/mudler/LocalAI/core/http/endpoints/openai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// ChatEndpoint handles Ollama-compatible /api/chat requests
func ChatEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, evaluator *templates.Evaluator, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OllamaChatRequest)
		if !ok || input.Model == "" {
			return ollamaError(c, 400, "model is required")
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return ollamaError(c, 400, "model configuration not found")
		}

		// Apply Ollama options to config
		applyOllamaOptions(input.Options, cfg)
		if err := applyOllamaFormat(input.Format, cfg); err != nil {
			return ollamaError(c, 400, err.Error())
		}

		// Convert Ollama messages and tools to OpenAI format
		openAIMessages := ollamaMessagesToOpenAI(input.Messages)
		openAITools, funcs := ollamaToolsToOpenAI(input.Tools)
		shouldUseFn := len(funcs) > 0

		// Build an OpenAI-compatible request
		openAIReq := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: input.Model},
			},
			Messages:  openAIMessages,
			Tools:     openAITools,
			Functions: funcs,
			Stream:    input.IsStream(),
			Context:   input.Context,
			Cancel:    input.Cancel,
		}
		if shouldUseFn {
			// llama.cpp rejects response_format alongside tools.
			cfg.ResponseFormatGrammar = false
		}

		if input.Options != nil {
			openAIReq.Temperature = input.Options.Temperature
			openAIReq.TopP = input.Options.TopP
			openAIReq.TopK = input.Options.TopK
			openAIReq.RepeatPenalty = input.Options.RepeatPenalty
			if input.Options.NumPredict != nil {
				openAIReq.Maxtokens = input.Options.NumPredict
			}
			if len(input.Options.Stop) > 0 {
				openAIReq.Stop = input.Options.Stop
			}
		}

		predInput := evaluator.TemplateMessages(*openAIReq, openAIReq.Messages, cfg, funcs, shouldUseFn)
		xlog.Debug("Ollama Chat - Prompt (after templating)", "prompt_len", len(predInput))

		if input.IsStream() {
			return handleOllamaChatStream(c, input, cfg, ml, cl, appConfig, predInput, openAIReq, funcs)
		}

		return handleOllamaChatNonStream(c, input, cfg, ml, cl, appConfig, predInput, openAIReq, funcs)
	}
}

func handleOllamaChatNonStream(c echo.Context, input *schema.OllamaChatRequest, cfg *config.ModelConfig, ml *model.ModelLoader, cl *config.ModelConfigLoader, appConfig *config.ApplicationConfig, predInput string, openAIReq *schema.OpenAIRequest, funcs functions.Functions) error {
	startTime := time.Now()
	var result string

	cb := func(s string, choices *[]schema.Choice) {
		result = s
	}

	_, tokenUsage, chatDeltas, err := openaiEndpoint.ComputeChoices(openAIReq, predInput, cfg, cl, appConfig, ml, cb, nil)
	if err != nil {
		xlog.Error("Ollama chat inference failed", "error", err)
		return ollamaError(c, 500, fmt.Sprintf("model inference failed: %v", err))
	}

	content := result
	var ollamaToolCalls []any
	if len(funcs) > 0 {
		toolCalls := functions.ToolCallsFromChatDeltas(chatDeltas)
		fromDeltas := len(toolCalls) > 0
		if !fromDeltas && result != "" {
			toolCalls = functions.ParseFunctionCall(result, cfg.FunctionsConfig)
		}
		toolCalls = filterDeclaredToolCalls(toolCalls, funcs)
		if len(toolCalls) > 0 {
			ollamaToolCalls = funcResultsToOllamaToolCalls(toolCalls)
			if fromDeltas {
				var sb strings.Builder
				for _, d := range chatDeltas {
					sb.WriteString(d.Content)
				}
				content = sb.String()
			} else {
				content = ""
			}
		}
	}

	totalDuration := time.Since(startTime)

	resp := schema.OllamaChatResponse{
		Model:     input.Model,
		CreatedAt: time.Now().UTC(),
		Message: schema.OllamaMessage{
			Role:      "assistant",
			Content:   content,
			ToolCalls: ollamaToolCalls,
		},
		Done:            true,
		DoneReason:      doneReason(tokenUsage.Completion, cfg.Maxtokens),
		TotalDuration:   totalDuration.Nanoseconds(),
		PromptEvalCount: tokenUsage.Prompt,
		EvalCount:       tokenUsage.Completion,
	}

	return c.JSON(200, resp)
}

func handleOllamaChatStream(c echo.Context, input *schema.OllamaChatRequest, cfg *config.ModelConfig, ml *model.ModelLoader, cl *config.ModelConfigLoader, appConfig *config.ApplicationConfig, predInput string, openAIReq *schema.OpenAIRequest, funcs functions.Functions) error {
	c.Response().Header().Set("Content-Type", "application/x-ndjson")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")

	startTime := time.Now()
	var rawStream strings.Builder

	tokenCallback := func(token string, usage backend.TokenUsage) bool {
		if len(funcs) > 0 {
			rawStream.WriteString(token)
		}
		chunk := schema.OllamaChatResponse{
			Model:     input.Model,
			CreatedAt: time.Now().UTC(),
			Message: schema.OllamaMessage{
				Role:    "assistant",
				Content: token,
			},
			Done: false,
		}
		return writeNDJSON(c, chunk)
	}

	_, tokenUsage, chatDeltas, err := openaiEndpoint.ComputeChoices(openAIReq, predInput, cfg, cl, appConfig, ml, func(s string, choices *[]schema.Choice) {}, tokenCallback)
	if err != nil {
		xlog.Error("Ollama chat stream inference failed", "error", err)
		// Ollama ends a failed stream with an {"error": ...} object, which
		// clients raise; a bare done chunk would look like an empty reply.
		writeNDJSON(c, map[string]string{"error": fmt.Sprintf("model inference failed: %v", err)})
		return nil
	}

	if len(funcs) > 0 {
		toolCalls := functions.ToolCallsFromChatDeltas(chatDeltas)
		if len(toolCalls) == 0 && rawStream.Len() > 0 {
			toolCalls = functions.ParseFunctionCall(rawStream.String(), cfg.FunctionsConfig)
		}
		toolCalls = filterDeclaredToolCalls(toolCalls, funcs)
		if len(toolCalls) > 0 {
			writeNDJSON(c, schema.OllamaChatResponse{
				Model:     input.Model,
				CreatedAt: time.Now().UTC(),
				Message: schema.OllamaMessage{
					Role:      "assistant",
					Content:   "",
					ToolCalls: funcResultsToOllamaToolCalls(toolCalls),
				},
				Done: false,
			})
		}
	}

	// Send final done message
	totalDuration := time.Since(startTime)
	finalChunk := schema.OllamaChatResponse{
		Model:           input.Model,
		CreatedAt:       time.Now().UTC(),
		Message:         schema.OllamaMessage{Role: "assistant", Content: ""},
		Done:            true,
		DoneReason:      doneReason(tokenUsage.Completion, cfg.Maxtokens),
		TotalDuration:   totalDuration.Nanoseconds(),
		PromptEvalCount: tokenUsage.Prompt,
		EvalCount:       tokenUsage.Completion,
	}
	writeNDJSON(c, finalChunk)

	return nil
}

// doneReason reports "length" when generation stopped because it used up the
// token budget (num_predict or the model's max_tokens), as Ollama does, and
// "stop" otherwise. It mirrors the "length" finish_reason of
// /v1/chat/completions and the "max_tokens" stop_reason of /v1/messages.
func doneReason(completionTokens int, maxTokens *int) string {
	if maxTokens != nil && *maxTokens > 0 && completionTokens >= *maxTokens {
		return "length"
	}
	return "stop"
}
