package ollama

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/xlog"
)

// writeNDJSON writes a JSON object followed by a newline to the response (NDJSON format)
func writeNDJSON(c echo.Context, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		xlog.Error("Failed to marshal NDJSON", "error", err)
		return false
	}
	_, err = fmt.Fprintf(c.Response().Writer, "%s\n", data)
	if err != nil {
		return false
	}
	c.Response().Flush()
	return true
}

// ollamaError sends an Ollama-compatible JSON error response
func ollamaError(c echo.Context, statusCode int, message string) error {
	return c.JSON(statusCode, map[string]string{"error": message})
}

// applyOllamaOptions applies Ollama options to the model configuration
func applyOllamaOptions(opts *schema.OllamaOptions, cfg *config.ModelConfig) {
	if opts == nil {
		return
	}
	if opts.Temperature != nil {
		cfg.Temperature = opts.Temperature
	}
	if opts.TopP != nil {
		cfg.TopP = opts.TopP
	}
	if opts.TopK != nil {
		cfg.TopK = opts.TopK
	}
	if opts.MinP != nil {
		cfg.MinP = opts.MinP
	}
	if opts.TypicalP != nil {
		cfg.TypicalP = opts.TypicalP
	}
	if opts.NumPredict != nil {
		cfg.Maxtokens = opts.NumPredict
	}
	if opts.Seed != nil {
		cfg.Seed = opts.Seed
	}
	if opts.RepeatPenalty != 0 {
		cfg.RepeatPenalty = opts.RepeatPenalty
	}
	if opts.RepeatLastN != 0 {
		cfg.RepeatLastN = opts.RepeatLastN
	}
	if opts.PresencePenalty != 0 {
		cfg.PresencePenalty = opts.PresencePenalty
	}
	if opts.FrequencyPenalty != 0 {
		cfg.FrequencyPenalty = opts.FrequencyPenalty
	}
	if len(opts.Stop) > 0 {
		cfg.StopWords = append(cfg.StopWords, opts.Stop...)
	}
	if opts.NumCtx > 0 {
		numCtx := opts.NumCtx
		// The model configuration / hardware-aware defaults have already
		// populated cfg.ContextSize by the time we get here. Treat any
		// existing positive value as the server-side ceiling: an
		// unauthenticated client must never be able to *raise* the context
		// window, since that drives KV-cache allocation and an oversized
		// value (e.g. 2,000,000,000) can trigger a catastrophic OOM. A
		// smaller num_ctx is still honored. See issue #11022.
		if cfg.ContextSize != nil && *cfg.ContextSize > 0 && numCtx > *cfg.ContextSize {
			numCtx = *cfg.ContextSize
		}
		// Regardless of the ceiling, keep the value int32-safe: ContextSize is
		// cast to int32 before it reaches the backend (core/backend/options.go),
		// so a value above math.MaxInt32 would silently wrap into a negative
		// context size when no smaller ceiling exists.
		if numCtx > math.MaxInt32 {
			numCtx = math.MaxInt32
		}
		cfg.ContextSize = &numCtx
	}
}

// applyOllamaFormat constrains the reply as Ollama's `format` asks: "json"
// for any JSON value, or a JSON schema object the reply must follow. It builds
// the same grammars as response_format on /v1/chat/completions, and hands the
// backend the same response_format, so llama.cpp with jinja lets a thinking
// model reason before the JSON constraint applies. Ollama tools are not passed
// to the backend, so there is no tool grammar to conflict with it.
func applyOllamaFormat(format any, cfg *config.ModelConfig) error {
	switch f := format.(type) {
	case nil:
		return nil
	case string:
		switch f {
		case "":
			return nil
		case "json":
			setOllamaResponseFormat(cfg, functions.JSONBNF, map[string]any{"type": "json_object"})
			return nil
		}
	case map[string]any:
		data, err := json.Marshal(f)
		if err != nil {
			return fmt.Errorf("format: %w", err)
		}
		var item functions.Item
		if err := json.Unmarshal(data, &item); err != nil {
			return fmt.Errorf("format: %w", err)
		}
		grammar, err := cfg.SchemaGrammar(functions.JSONFunctionStructure{
			AnyOf: []functions.Item{item},
			Defs:  item.Defs,
		})
		if err != nil {
			return fmt.Errorf("format: cannot build a grammar from the JSON schema: %w", err)
		}
		setOllamaResponseFormat(cfg, grammar, map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"schema": f},
		})
		return nil
	}
	return errors.New(`format must be "json" or a JSON schema object`)
}

// setOllamaResponseFormat sets the grammar together with the response_format it
// was built from.
func setOllamaResponseFormat(cfg *config.ModelConfig, grammar string, responseFormat map[string]any) {
	cfg.Grammar = grammar
	cfg.ResponseFormatMap = responseFormat
	cfg.ResponseFormatGrammar = true
}

// ollamaMessagesToOpenAI converts Ollama messages to OpenAI-compatible messages
func ollamaMessagesToOpenAI(messages []schema.OllamaMessage) []schema.Message {
	var result []schema.Message
	for _, msg := range messages {
		openAIMsg := schema.Message{
			Role:          msg.Role,
			StringContent: msg.Content,
			Content:       msg.Content,
		}

		// Backends take plain base64, as the OpenAI endpoints send it: a
		// data URI prefix breaks their decoders.
		for _, img := range msg.Images {
			b64, err := utils.NormalizeInlineBase64(img)
			if err != nil {
				xlog.Warn("Skipping invalid image data", "error", err)
				continue
			}
			openAIMsg.StringImages = append(openAIMsg.StringImages, b64)
		}

		result = append(result, openAIMsg)
	}
	return result
}
