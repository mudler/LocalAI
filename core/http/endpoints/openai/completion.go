package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/priority"
	"github.com/mudler/LocalAI/core/privacy"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// validateStreamingPromptStrings enforces that a streaming completion request
// resolves to exactly one prompt string. Malformed inputs — an omitted prompt,
// an empty array, or an array whose elements do not reduce to a single string —
// return a 400 error instead of panicking on PromptStrings[0] or opening a
// half-written event stream (which Echo surfaces as a 500). See issue #11021.
func validateStreamingPromptStrings(cfg *config.ModelConfig) error {
	if len(cfg.PromptStrings) != 1 {
		return echo.NewHTTPError(http.StatusBadRequest, "streaming completions require exactly one prompt string")
	}
	return nil
}

// CompletionEndpoint is the OpenAI Completion API endpoint https://platform.openai.com/docs/api-reference/completions
// @Summary Generate completions for a given prompt and model.
// @Tags inference
// @Param request body schema.OpenAIRequest true "query params"
// @Success 200 {object} schema.OpenAIResponse "Response"
// @Router /v1/completions [post]
func CompletionEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, evaluator *templates.Evaluator, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	process := func(id string, s string, req *schema.OpenAIRequest, config *config.ModelConfig, loader *model.ModelLoader, responses chan schema.OpenAIResponse, extraUsage bool) error {
		tokenCallback := func(s string, tokenUsage backend.TokenUsage) bool {
			created := int(time.Now().Unix())

			usage := streamUsageFromTokenUsage(tokenUsage, extraUsage)
			// Usage rides on the struct for the consumer to track the
			// running cumulative; the consumer strips it before marshalling
			// so intermediate chunks stay OpenAI-spec compliant.
			usageForChunk := usage
			resp := schema.OpenAIResponse{
				ID:      id,
				Created: created,
				Model:   req.Model, // we have to return what the user sent here, due to OpenAI spec.
				Choices: []schema.Choice{
					{
						Index:        0,
						Text:         s,
						FinishReason: nil,
					},
				},
				Object: "text_completion",
				Usage:  &usageForChunk,
			}
			xlog.Debug("Sending goroutine", "text", s)

			responses <- resp
			return true
		}
		_, _, _, err := ComputeChoices(req, s, config, cl, appConfig, loader, func(s string, c *[]schema.Choice) {}, tokenCallback)
		close(responses)
		return err
	}

	return func(c echo.Context) error {
		created := int(time.Now().Unix())

		// Handle Correlation
		id := c.Request().Header.Get("X-Correlation-ID")
		if id == "" {
			id = uuid.New().String()
		}
		extraUsage := c.Request().Header.Get("Extra-Usage") != ""

		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest)
		if !ok || input.Model == "" {
			return echo.ErrBadRequest
		}

		config, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || config == nil {
			return echo.ErrBadRequest
		}

		// n is optional and 0 means one choice; a negative n would skip the
		// generation loop and answer with no choices at all.
		if input.N < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'n'")
		}

		if config.ResponseFormatMap != nil {
			d := schema.ChatCompletionResponseFormat{}
			dat, _ := json.Marshal(config.ResponseFormatMap)
			_ = json.Unmarshal(dat, &d)
			switch d.Type {
			case "json_object":
				input.Grammar = functions.JSONBNF
			case "json_schema":
				js := schema.JsonSchemaRequest{}
				_ = json.Unmarshal(dat, &js)
				g, err := config.SchemaGrammar(functions.JSONFunctionStructure{
					AnyOf: []functions.Item{js.JsonSchema.Schema},
					Defs:  js.JsonSchema.Schema.Defs,
				})
				if err != nil {
					xlog.Error("Failed generating grammar", "error", err)
					return echo.NewHTTPError(http.StatusBadRequest, "response_format: cannot build a grammar from the json_schema: "+err.Error())
				}
				input.Grammar = g
			}
		}

		// An empty request grammar keeps the one from the model config.
		if input.Grammar != "" {
			config.Grammar = input.Grammar
		}

		// The request middleware also copies echo into the model config, which
		// makes Finetune prepend the templated prompt. This endpoint echoes the
		// prompt as sent, so turn that off or the prompt comes back twice.
		if input.Echo {
			config.Echo = false
		}

		xlog.Debug("Parameter Config", "config", config)

		if input.Stream {
			xlog.Debug("Stream request received")

			// Validate before writing any SSE headers so a malformed request
			// yields a 400 JSON error instead of a half-opened event stream
			// (which Echo would otherwise surface as a 500). See issue #11021.
			if err := validateStreamingPromptStrings(config); err != nil {
				return err
			}

			c.Response().Header().Set("Content-Type", "text/event-stream")
			c.Response().Header().Set("Cache-Control", "no-cache")
			c.Response().Header().Set("Connection", "keep-alive")

			// Response/output PII redaction is out of scope for now —
			// redaction runs request-side via the NER middleware only.
			predInput := config.PromptStrings[0]

			templatedInput, err := evaluator.EvaluateTemplateForPrompt(templates.CompletionPromptTemplate, *config, templates.PromptTemplateData{
				Input:           predInput,
				SystemPrompt:    config.RenderedSystemPrompt(time.Now()),
				ReasoningEffort: input.ReasoningEffort,
				Metadata:        input.Metadata,
			})
			if err == nil {
				predInput = templatedInput
				xlog.Debug("Template found, input modified", "input", privacy.Redact(c.Request().Context(), predInput))
			}

			responses := make(chan schema.OpenAIResponse)

			ended := make(chan error)
			go func() {
				ended <- process(id, predInput, input, config, ml, responses, extraUsage)
			}()

			var latestUsage *schema.OpenAIUsage
			wroteChunk := false

			// echo: the prompt goes out as its own chunk, just before the first
			// generated one, so that an early backend error still gets an HTTP
			// status.
			writeEcho := func() error {
				if !input.Echo || wroteChunk {
					return nil
				}
				respData, err := json.Marshal(schema.OpenAIResponse{
					ID:          id,
					Created:     created,
					Model:       input.Model,
					Choices:     []schema.Choice{{Index: 0, Text: config.PromptStrings[0]}},
					Object:      "text_completion",
					ServiceTier: priority.Of(input.Context).ServiceTier(),
				})
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(c.Response().Writer, "data: %s\n\n", respData)
				wroteChunk = true
				return err
			}

		LOOP:
			for {
				select {
				case ev := <-responses:
					if len(ev.Choices) == 0 {
						xlog.Debug("No choices in the response, skipping")
						continue
					}
					// Capture running cumulative usage for the optional trailer
					// emitted after the final stop chunk when include_usage=true.
					// Done before the PII filter so a fully-buffered chunk
					// (which we drop from the wire) still contributes to the
					// running total.
					if ev.Usage != nil {
						latestUsage = ev.Usage
					}
					// OpenAI streaming spec: intermediate chunks must NOT
					// carry a `usage` field. Strip the tracking copy now.
					ev.Usage = nil
					// OpenAI echoes the tier that applied in every chunk.
					ev.ServiceTier = priority.Of(input.Context).ServiceTier()
					respData, err := json.Marshal(ev)
					if err != nil {
						xlog.Debug("Failed to marshal response", "error", err)
						continue
					}

					xlog.Debug("Sending chunk", "chunk", privacy.Redact(c.Request().Context(), string(respData)))
					if err := writeEcho(); err != nil {
						return err
					}
					_, err = fmt.Fprintf(c.Response().Writer, "data: %s\n\n", string(respData))
					if err != nil {
						return err
					}
					wroteChunk = true
					c.Response().Flush()
				case err := <-ended:
					if err == nil {
						break LOOP
					}
					xlog.Error("Stream ended with error", "error", err)

					// Same handling as /v1/chat/completions: before the first
					// chunk the status line is still open, so answer with a
					// real HTTP error; afterwards end the stream with an
					// OpenAI error object instead of presenting the failure
					// as generated text with finish_reason "stop".
					if !wroteChunk {
						h := c.Response().Header()
						h.Del("Content-Type")
						h.Del("Cache-Control")
						h.Del("Connection")
						return backendRequestError(err)
					}

					errorResp := schema.ErrorResponse{
						Error: &schema.APIError{
							Message: err.Error(),
							Type:    "server_error",
							Code:    "server_error",
						},
					}
					errorData, marshalErr := json.Marshal(errorResp)
					if marshalErr != nil {
						xlog.Error("Failed to marshal error response", "error", marshalErr)
						fmt.Fprintf(c.Response().Writer, "data: {\"error\":{\"message\":\"Internal error\",\"type\":\"server_error\"}}\n\n")
					} else {
						fmt.Fprintf(c.Response().Writer, "data: %s\n\n", string(errorData))
					}
					fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
					c.Response().Flush()
					return nil
				}
			}

			// A completion with no tokens still echoes the prompt.
			if err := writeEcho(); err != nil {
				return err
			}

			stopReason := FinishReasonStop
			if latestUsage != nil && reachedTokenBudget(latestUsage.CompletionTokens, config.Maxtokens) {
				// Generation stopped because it hit the max_tokens ceiling
				// rather than a natural stop — report "length" (issue #9716).
				stopReason = FinishReasonLength
			}
			resp := &schema.OpenAIResponse{
				ID:      id,
				Created: created,
				Model:   input.Model, // we have to return what the user sent here, due to OpenAI spec.
				Choices: []schema.Choice{
					{
						Index:        0,
						FinishReason: &stopReason,
					},
				},
				Object:      "text_completion",
				ServiceTier: priority.Of(input.Context).ServiceTier(),
			}
			respData, _ := json.Marshal(resp)

			pt, ct := 0, 0
			if latestUsage != nil {
				pt = latestUsage.PromptTokens
				ct = latestUsage.CompletionTokens
			}
			middleware.StampUsage(c, input.Model, pt, ct)

			fmt.Fprintf(c.Response().Writer, "data: %s\n\n", respData)

			// Trailing usage chunk per OpenAI spec: emit only when the caller
			// opted in via stream_options.include_usage.
			if input.StreamOptions != nil && input.StreamOptions.IncludeUsage && latestUsage != nil {
				trailer := streamUsageTrailerJSON(id, input.Model, "text_completion", created, *latestUsage, priority.Of(input.Context).ServiceTier())
				_, _ = fmt.Fprintf(c.Response().Writer, "data: %s\n\n", trailer)
			}

			fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
			c.Response().Flush()
			return nil
		}

		// The request middleware only keeps string prompts: a token array
		// ([1,2,3] or [[1,2],[3,4]]), an empty array or a missing prompt leave
		// nothing to complete, and the loop below would answer 200 with no
		// choices. Reject it like the OpenAI API does.
		if len(config.PromptStrings) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "prompt is required: pass a string or an array of strings (token arrays are not supported)")
		}

		var result []schema.Choice

		totalTokenUsage := backend.TokenUsage{}

		for _, i := range config.PromptStrings {
			prompt := i
			templatedInput, err := evaluator.EvaluateTemplateForPrompt(templates.CompletionPromptTemplate, *config, templates.PromptTemplateData{
				SystemPrompt:    config.RenderedSystemPrompt(time.Now()),
				Input:           i,
				ReasoningEffort: input.ReasoningEffort,
				Metadata:        input.Metadata,
			})
			if err == nil {
				i = templatedInput
				xlog.Debug("Template found, input modified", "input", i)
			}

			r, tokenUsage, _, err := ComputeChoices(
				input, i, config, cl, appConfig, ml, func(s string, c *[]schema.Choice) {
					stopReason := FinishReasonStop
					if input.Echo {
						s = prompt + s
					}
					*c = append(*c, schema.Choice{Text: s, FinishReason: &stopReason, Index: len(result) + len(*c)})
				}, nil)
			if err != nil {
				return err
			}

			totalTokenUsage.Prompt += tokenUsage.Prompt
			totalTokenUsage.Completion += tokenUsage.Completion
			totalTokenUsage.CachedTokens += tokenUsage.CachedTokens
			totalTokenUsage.TimingTokenGeneration += tokenUsage.TimingTokenGeneration
			totalTokenUsage.TimingPromptProcessing += tokenUsage.TimingPromptProcessing

			result = append(result, r...)
		}

		usage := streamUsageFromTokenUsage(totalTokenUsage, extraUsage)

		resp := &schema.OpenAIResponse{
			ID:      id,
			Created: created,
			Model:   input.Model, // we have to return what the user sent here, due to OpenAI spec.
			Choices: result,
			Object:  "text_completion",
			Usage:   &usage,
			// The tier that applied, as OpenAI echoes it.
			ServiceTier: priority.Of(input.Context).ServiceTier(),
		}

		jsonResult, _ := json.Marshal(resp)
		xlog.Debug("Response", "response", privacy.Redact(c.Request().Context(), string(jsonResult)))

		middleware.StampUsage(c, input.Model, totalTokenUsage.Prompt, totalTokenUsage.Completion)

		// Return the prediction in the response body
		return c.JSON(200, resp)
	}
}
