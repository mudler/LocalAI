package anthropic

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	openaiEndpoint "github.com/mudler/LocalAI/core/http/endpoints/openai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/http/sse"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// MessagesEndpoint is the Anthropic Messages API endpoint
// https://docs.anthropic.com/claude/reference/messages_post
// @Summary Generate a message response for the given messages and model.
// @Tags inference
// @Param request body schema.AnthropicRequest true "query params"
// @Success 200 {object} schema.AnthropicResponse "Response"
// @Router /v1/messages [post]
func MessagesEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, evaluator *templates.Evaluator, appConfig *config.ApplicationConfig, agentControl mcpTools.AgentControl) echo.HandlerFunc {
	return func(c echo.Context) error {
		id := uuid.New().String()

		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.AnthropicRequest)
		if !ok || input.Model == "" {
			return sendAnthropicError(c, 400, "invalid_request_error", "model is required")
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return sendAnthropicError(c, 400, "invalid_request_error", "model configuration not found")
		}

		if input.MaxTokens <= 0 {
			return sendAnthropicError(c, 400, "invalid_request_error", "max_tokens is required and must be greater than 0")
		}

		xlog.Debug("Anthropic Messages endpoint configuration read", "config", cfg)

		if cfg.DropsClientTools() {
			input.Tools = nil
			input.ToolChoice = nil
		}

		// Cloud-proxy bail. Same shape as the OpenAI chat endpoint —
		// forwards via the cloud-proxy gRPC backend.
		if cfg.IsCloudProxyBackendPassthrough() {
			return forwardCloudProxyAnthropicViaBackend(c, cfg, input, ml, appConfig)
		}

		// Convert Anthropic messages to OpenAI format for internal processing
		openAIMessages := convertAnthropicMessages(input, cfg.InlineMedia())

		// Convert Anthropic tools to internal Functions format
		funcs, shouldUseFn := convertAnthropicTools(input, cfg)

		// Add-on tools need a per-request actor and the host broker; this
		// surface does not serve them and says so.
		if mcpTools.AddonToolsFromMetadata(input.Metadata) {
			return mcpTools.RejectAddonTools(c)
		}

		// MCP injection: prompts, resources, and tools
		var mcpExecutor mcpTools.ToolExecutor
		mcpServers := mcpTools.MCPServersFromMetadata(input.Metadata)
		mcpPromptName, mcpPromptArgs := mcpTools.MCPPromptFromMetadata(input.Metadata)
		mcpResourceURIs := mcpTools.MCPResourcesFromMetadata(input.Metadata)

		if (len(mcpServers) > 0 || mcpPromptName != "" || len(mcpResourceURIs) > 0) && (cfg.MCP.Servers != "" || cfg.MCP.Stdio != "") {
			remote, stdio, mcpErr := cfg.MCP.MCPConfigFromYAML()
			if mcpErr == nil {
				mcpExecutor = mcpTools.NewToolExecutor(c.Request().Context(), agentControl, cfg.MCPSessionKey(), remote, stdio, mcpServers)

				// Prompt and resource injection (pre-processing step — resolves locally regardless of distributed mode)
				namedSessions, sessErr := mcpTools.NamedSessionsFromMCPConfig(cfg.MCPSessionKey(), remote, stdio, mcpServers)
				if sessErr == nil && len(namedSessions) > 0 {
					mcpCtx, _ := mcpTools.InjectMCPContext(c.Request().Context(), namedSessions, mcpPromptName, mcpPromptArgs, mcpResourceURIs)
					if mcpCtx != nil {
						openAIMessages = append(mcpCtx.PromptMessages, openAIMessages...)
						mcpTools.AppendResourceSuffix(openAIMessages, mcpCtx.ResourceSuffix)
					}
				}

				// Tool injection via executor
				if mcpExecutor.HasTools() {
					mcpFuncs, discErr := mcpExecutor.DiscoverTools(c.Request().Context())
					if discErr == nil {
						for _, fn := range mcpFuncs {
							funcs = append(funcs, fn)
						}
						shouldUseFn = len(funcs) > 0 && cfg.ShouldUseFunctions()
						xlog.Debug("Anthropic MCP tools injected", "count", len(mcpFuncs), "total_funcs", len(funcs))
					} else {
						xlog.Error("Failed to discover MCP tools", "error", discErr)
					}
				}
			} else {
				xlog.Error("Failed to parse MCP config", "error", mcpErr)
			}
		}

		// Create an OpenAI-compatible request for internal processing
		openAIReq := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				BasicModelRequest: schema.BasicModelRequest{Model: input.Model},
				Temperature:       input.Temperature,
				TopK:              input.TopK,
				TopP:              input.TopP,
				Maxtokens:         &input.MaxTokens,
			},
			Messages: openAIMessages,
			Stream:   input.Stream,
			Context:  input.Context,
			Cancel:   input.Cancel,
		}

		// Set stop sequences
		if len(input.StopSequences) > 0 {
			openAIReq.Stop = input.StopSequences
		}

		// Merge config settings
		if input.Temperature != nil {
			cfg.Temperature = input.Temperature
		}
		if input.TopK != nil {
			cfg.TopK = input.TopK
		}
		if input.TopP != nil {
			cfg.TopP = input.TopP
		}
		cfg.Maxtokens = &input.MaxTokens
		if len(input.StopSequences) > 0 {
			cfg.StopWords = append(cfg.StopWords, input.StopSequences...)
		}

		// Template the prompt with tools if available
		predInput := evaluator.TemplateMessages(*openAIReq, openAIReq.Messages, cfg, funcs, shouldUseFn)
		xlog.Debug("Anthropic Messages - Prompt (after templating)", "prompt", privacy.Redact(c.Request().Context(), predInput))

		if input.Stream {
			return handleAnthropicStream(c, id, input, cfg, ml, cl, appConfig, predInput, openAIReq, funcs, shouldUseFn, mcpExecutor, evaluator)
		}

		return handleAnthropicNonStream(c, id, input, cfg, ml, cl, appConfig, predInput, openAIReq, funcs, shouldUseFn, mcpExecutor, evaluator)
	}
}

func handleAnthropicNonStream(c echo.Context, id string, input *schema.AnthropicRequest, cfg *config.ModelConfig, ml *model.ModelLoader, cl *config.ModelConfigLoader, appConfig *config.ApplicationConfig, predInput string, openAIReq *schema.OpenAIRequest, funcs functions.Functions, shouldUseFn bool, mcpExecutor mcpTools.ToolExecutor, evaluator *templates.Evaluator) error {
	mcpMaxIterations := 10
	if cfg.Agent.MaxIterations > 0 {
		mcpMaxIterations = cfg.Agent.MaxIterations
	}
	hasMCPTools := mcpExecutor != nil && mcpExecutor.HasTools()

	for mcpIteration := 0; mcpIteration <= mcpMaxIterations; mcpIteration++ {
		// Re-template on each MCP iteration since messages may have changed
		if mcpIteration > 0 {
			predInput = evaluator.TemplateMessages(*openAIReq, openAIReq.Messages, cfg, funcs, shouldUseFn)
			xlog.Debug("Anthropic MCP re-templating", "iteration", mcpIteration, "prompt_len", len(predInput))
		}

		// Populate openAIReq fields for ComputeChoices
		openAIReq.Tools = convertFuncsToOpenAITools(funcs)
		openAIReq.ToolsChoice = openAIToolChoice(input.ToolChoice)
		openAIReq.Metadata = input.Metadata

		var result string
		cb := func(s string, c *[]schema.Choice) {
			result = s
		}
		_, tokenUsage, chatDeltas, err := openaiEndpoint.ComputeChoices(openAIReq, predInput, cfg, cl, appConfig, ml, cb, nil)
		if err != nil {
			xlog.Error("Anthropic model inference failed", "error", err)
			return sendAnthropicError(c, 500, "api_error", fmt.Sprintf("model inference failed: %v", err))
		}

		// Try pre-parsed tool calls from C++ autoparser first, fall back to text parsing
		var toolCalls []functions.FuncCallResults
		fromDeltas := false
		if deltaToolCalls := functions.ToolCallsFromChatDeltas(chatDeltas); len(deltaToolCalls) > 0 {
			xlog.Debug("[ChatDeltas] Anthropic: using pre-parsed tool calls", "count", len(deltaToolCalls))
			toolCalls = deltaToolCalls
			fromDeltas = true
		} else {
			xlog.Debug("[ChatDeltas] Anthropic: no pre-parsed tool calls, falling back to Go-side text parsing")
			toolCalls = functions.ParseFunctionCall(result, cfg.FunctionsConfig)
		}

		// Unless LocalAI sent its own grammar, drop the calls that do not fit
		// the request's tools, from either source (see
		// functions.ValidatesToolCalls). A call to a declared tool is kept
		// even when its arguments do not fit, so the client can refuse it; a
		// call to an undeclared tool is dropped. With none left, the response
		// is a text block: the model's text, or a sentence saying the tool is
		// not available when there is none.
		answerText := result
		if len(toolCalls) > 0 && functions.ValidatesToolCalls(cfg.Grammar, cfg.FunctionsConfig, funcs) {
			source := functions.DropSourceText
			if fromDeltas {
				source = functions.DropSourceAutoparser
			}
			dc := functions.DropContext{Model: cfg.Name, Source: source, Ended: functions.DropEnded(tokenUsage.Completion, &input.MaxTokens)}
			valid, dropped := functions.SplitFuncCallsFor(dc, toolCalls, funcs, "", serverSideTool(mcpExecutor))
			toolCalls = valid
			if len(dropped) > 0 && len(valid) == 0 {
				content := result
				if strings.TrimSpace(content) == "" {
					content = functions.ContentFromChatDeltas(chatDeltas)
				}
				if strings.TrimSpace(content) == "" {
					content = functions.UnavailableToolText(dropped)
				}
				answerText = content
			}
		}

		// MCP server-side tool execution: if any tool calls are MCP tools, execute and loop
		if hasMCPTools && shouldUseFn && len(toolCalls) > 0 {
			var hasMCPCalls bool
			for _, tc := range toolCalls {
				if mcpExecutor != nil && mcpExecutor.IsTool(tc.Name) {
					hasMCPCalls = true
					break
				}
			}
			if hasMCPCalls {
				// Append assistant message with tool_calls to conversation
				assistantMsg := schema.Message{
					Role:    "assistant",
					Content: result,
				}
				for i, tc := range toolCalls {
					toolCallID := tc.ID
					if toolCallID == "" {
						toolCallID = fmt.Sprintf("toolu_%s_%d", id, i)
					}
					assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, schema.ToolCall{
						Index: i,
						ID:    toolCallID,
						Type:  "function",
						FunctionCall: schema.FunctionCall{
							Name:      tc.Name,
							Arguments: tc.Arguments,
						},
					})
				}
				openAIReq.Messages = append(openAIReq.Messages, assistantMsg)

				// Execute each MCP tool call and append results
				for _, tc := range assistantMsg.ToolCalls {
					if mcpExecutor == nil || !mcpExecutor.IsTool(tc.FunctionCall.Name) {
						continue
					}
					xlog.Debug("Executing MCP tool (Anthropic)", "tool", tc.FunctionCall.Name, "iteration", mcpIteration)
					toolResult, toolErr := mcpExecutor.ExecuteTool(
						c.Request().Context(), tc.FunctionCall.Name, tc.FunctionCall.Arguments,
					)
					if toolErr != nil {
						xlog.Error("MCP tool execution failed", "tool", tc.FunctionCall.Name, "error", toolErr)
						toolResult = fmt.Sprintf("Error: %v", toolErr)
					}
					openAIReq.Messages = append(openAIReq.Messages, schema.Message{
						Role:          "tool",
						Content:       toolResult,
						StringContent: toolResult,
						ToolCallID:    tc.ID,
						Name:          tc.FunctionCall.Name,
					})
				}

				xlog.Debug("Anthropic MCP tools executed, re-running inference", "iteration", mcpIteration)
				continue // next MCP iteration
			}
		}

		// No MCP tools to execute, build and return response.
		// Reasoning surfaces as a thinking block only when the client opted in,
		// matching Anthropic's extended-thinking gating.
		reasoning := functions.ReasoningFromChatDeltas(chatDeltas)
		thinkingEnabled := input.Thinking != nil && input.Thinking.Type == "enabled"

		var contentBlocks []schema.AnthropicContentBlock
		var stopReason string

		if shouldUseFn && len(toolCalls) > 0 {
			stopReason = "tool_use"
			contentBlocks = buildAnthropicContentBlocks(buildParams{
				reasoning:       reasoning,
				thinkingEnabled: thinkingEnabled,
				text:            functions.ParseTextContent(result, cfg.FunctionsConfig),
				toolCalls:       funcResultsToToolCalls(toolCalls),
				id:              id,
			})
		} else if !shouldUseFn && cfg.FunctionsConfig.AutomaticToolParsingFallback && result != "" {
			// Automatic tool parsing fallback: no tools in request but model emitted tool call markup
			parsed := functions.ParseFunctionCall(result, cfg.FunctionsConfig)
			if len(parsed) > 0 {
				stopReason = "tool_use"
				contentBlocks = buildAnthropicContentBlocks(buildParams{
					reasoning:       reasoning,
					thinkingEnabled: thinkingEnabled,
					text:            functions.StripToolCallMarkup(result),
					toolCalls:       funcResultsToToolCalls(parsed),
					id:              id,
				})
			} else {
				stopReason = "end_turn"
				contentBlocks = buildAnthropicContentBlocks(buildParams{
					reasoning:       reasoning,
					thinkingEnabled: thinkingEnabled,
					text:            result,
					id:              id,
				})
			}
		} else {
			stopReason = "end_turn"
			contentBlocks = buildAnthropicContentBlocks(buildParams{
				reasoning:       reasoning,
				thinkingEnabled: thinkingEnabled,
				text:            answerText,
				id:              id,
			})
		}

		// Anthropic responses must carry at least one content block; keep the
		// empty-text fallback the pre-refactor assembly guaranteed.
		if len(contentBlocks) == 0 {
			contentBlocks = []schema.AnthropicContentBlock{{Type: "text", Text: answerText}}
		}
		stopReason = budgetStopReason(stopReason, tokenUsage.Completion, input.MaxTokens)

		resp := &schema.AnthropicResponse{
			ID:         fmt.Sprintf("msg_%s", id),
			Type:       "message",
			Role:       "assistant",
			Model:      input.Model,
			StopReason: &stopReason,
			Content:    contentBlocks,
			Usage: schema.AnthropicUsage{
				InputTokens:  tokenUsage.Prompt,
				OutputTokens: tokenUsage.Completion,
			},
		}

		if respData, err := json.Marshal(resp); err == nil {
			xlog.Debug("Anthropic Response", "response", privacy.Redact(c.Request().Context(), string(respData)))
		}

		middleware.StampUsage(c, input.Model, tokenUsage.Prompt, tokenUsage.Completion)

		return c.JSON(200, resp)
	} // end MCP iteration loop

	return sendAnthropicError(c, 500, "api_error", "MCP iteration limit reached")
}

func handleAnthropicStream(c echo.Context, id string, input *schema.AnthropicRequest, cfg *config.ModelConfig, ml *model.ModelLoader, cl *config.ModelConfigLoader, appConfig *config.ApplicationConfig, predInput string, openAIReq *schema.OpenAIRequest, funcs functions.Functions, shouldUseFn bool, mcpExecutor mcpTools.ToolExecutor, evaluator *templates.Evaluator) error {
	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")

	// Response/output PII redaction is out of scope for now — redaction
	// runs request-side only (the NER middleware).

	// Send message_start event
	messageStart := schema.AnthropicStreamEvent{
		Type: "message_start",
		Message: &schema.AnthropicStreamMessage{
			ID:      fmt.Sprintf("msg_%s", id),
			Type:    "message",
			Role:    "assistant",
			Content: []schema.AnthropicContentBlock{},
			Model:   input.Model,
			Usage:   schema.AnthropicUsage{InputTokens: 0, OutputTokens: 0},
		},
	}
	sendAnthropicSSE(c, messageStart)

	mcpMaxIterations := 10
	if cfg.Agent.MaxIterations > 0 {
		mcpMaxIterations = cfg.Agent.MaxIterations
	}
	hasMCPTools := mcpExecutor != nil && mcpExecutor.HasTools()

	// Reasoning streams as a thinking block only when the client opted in.
	thinkingEnabled := input.Thinking != nil && input.Thinking.Type == "enabled"

	for mcpIteration := 0; mcpIteration <= mcpMaxIterations; mcpIteration++ {
		// Re-template on MCP iterations
		if mcpIteration > 0 {
			predInput = evaluator.TemplateMessages(*openAIReq, openAIReq.Messages, cfg, funcs, shouldUseFn)
			xlog.Debug("Anthropic MCP stream re-templating", "iteration", mcpIteration)
		}

		// Track accumulated content for tool call detection. parsedLen is the
		// length of the output at the last tool-call parse: a parse of the
		// same output finds the same calls, which were emitted already.
		var accumulatedContent functions.StreamOutput
		// fnParser keeps its parse work across tokens; it finds what a parse
		// of the whole output finds.
		fnParser := functions.NewStreamFunctionCallParser(cfg.FunctionsConfig)
		parsedLen := -1
		currentBlockIndex := 0
		inToolCall := false
		toolCallsEmitted := 0

		// Send initial content_block_start event
		contentBlockStart := schema.AnthropicStreamEvent{
			Type:         "content_block_start",
			Index:        intPtr(currentBlockIndex),
			ContentBlock: &schema.AnthropicContentBlock{Type: "text", Text: ""},
		}
		sendAnthropicSSE(c, contentBlockStart)

		// Collect tool calls for MCP execution
		var collectedToolCalls []functions.FuncCallResults

		// Unless LocalAI sent its own grammar, tool calls are checked against
		// the request's tools, from either source (see
		// functions.ValidatesToolCalls). Calls parsed from the text as it
		// streams are checked when they first appear: textCallsChecked counts
		// the parsed calls checked so far and validTextCalls keeps the ones
		// to return (calls to declared tools, whatever their arguments).
		// tool_use blocks are emitted from validTextCalls only, so a call to
		// an undeclared tool never opens a block and its text streams as text
		// like any other. The autoparser's calls are checked after inference,
		// before their blocks are emitted.
		validateCalls := functions.ValidatesToolCalls(cfg.Grammar, cfg.FunctionsConfig, funcs)
		textCallsChecked := 0
		var validTextCalls []functions.FuncCallResults

		// SSE keepalive: send comment pings every 3s until the first token arrives.
		// This prevents clients (e.g. Claude Code) from timing out while the model loads or processes the prompt.
		firstTokenReceived := make(chan struct{})
		keepaliveDone := make(chan struct{})
		go func() {
			defer close(keepaliveDone)
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-firstTokenReceived:
					return
				case <-c.Request().Context().Done():
					return
				case <-ticker.C:
					fmt.Fprintf(c.Response().Writer, "event: ping\ndata: {\"type\": \"ping\"}\n\n")
					c.Response().Flush()
				}
			}
		}()
		firstTokenOnce := sync.Once{}

		tokenCallback := func(token string, usage backend.TokenUsage) bool {
			firstTokenOnce.Do(func() {
				close(firstTokenReceived)
				<-keepaliveDone // wait for keepalive goroutine to exit before writing
			})
			accumulatedContent.Write(token)
			fnParser.Write(token)

			if shouldUseFn && accumulatedContent.Len() != parsedLen && accumulatedContent.MayHoldFunctionCall(cfg.FunctionsConfig) {
				parsedLen = accumulatedContent.Len()
				toolCalls := fnParser.Parse()
				if validateCalls {
					for ; textCallsChecked < len(toolCalls); textCallsChecked++ {
						tc := toolCalls[textCallsChecked]
						forward, _ := functions.SplitFuncCallsFor(functions.DropContext{Model: cfg.Name, Source: functions.DropSourceText}, []functions.FuncCallResults{tc}, funcs, "", serverSideTool(mcpExecutor))
						validTextCalls = append(validTextCalls, forward...)
					}
					toolCalls = validTextCalls
				}

				if len(toolCalls) > toolCallsEmitted {
					if !inToolCall && currentBlockIndex == 0 {
						sendAnthropicSSE(c, schema.AnthropicStreamEvent{
							Type:  "content_block_stop",
							Index: intPtr(currentBlockIndex),
						})
						currentBlockIndex++
						inToolCall = true
					}

					for i := toolCallsEmitted; i < len(toolCalls); i++ {
						tc := toolCalls[i]
						sendAnthropicSSE(c, schema.AnthropicStreamEvent{
							Type:  "content_block_start",
							Index: intPtr(currentBlockIndex),
							ContentBlock: &schema.AnthropicContentBlock{
								Type: "tool_use",
								ID:   fmt.Sprintf("toolu_%s_%d", id, i),
								Name: tc.Name,
							},
						})
						sendAnthropicSSE(c, schema.AnthropicStreamEvent{
							Type:  "content_block_delta",
							Index: intPtr(currentBlockIndex),
							Delta: &schema.AnthropicStreamDelta{
								Type:        "input_json_delta",
								PartialJSON: anthropicInputJSON(tc.Arguments),
							},
						})
						sendAnthropicSSE(c, schema.AnthropicStreamEvent{
							Type:  "content_block_stop",
							Index: intPtr(currentBlockIndex),
						})
						currentBlockIndex++
					}
					collectedToolCalls = toolCalls
					toolCallsEmitted = len(toolCalls)
					return true
				}
			}

			if !inToolCall && token != "" {
				sendAnthropicSSE(c, schema.AnthropicStreamEvent{
					Type:  "content_block_delta",
					Index: intPtr(0),
					Delta: &schema.AnthropicStreamDelta{
						Type: "text_delta",
						Text: token,
					},
				})
			}
			return true
		}

		// Populate openAIReq fields for ComputeChoices
		openAIReq.Tools = convertFuncsToOpenAITools(funcs)
		openAIReq.ToolsChoice = openAIToolChoice(input.ToolChoice)
		openAIReq.Metadata = input.Metadata

		_, tokenUsage, chatDeltas, err := openaiEndpoint.ComputeChoices(openAIReq, predInput, cfg, cl, appConfig, ml, func(s string, c *[]schema.Choice) {}, tokenCallback)

		// Stop the keepalive goroutine now that inference is done
		firstTokenOnce.Do(func() { close(firstTokenReceived) })
		<-keepaliveDone

		if err != nil {
			xlog.Error("Anthropic stream model inference failed", "error", err)
			sendAnthropicSSE(c, schema.AnthropicStreamEvent{
				Type: "error",
				Error: &schema.AnthropicError{
					Type:    "api_error",
					Message: fmt.Sprintf("model inference failed: %v", err),
				},
			})
			return nil
		}

		// Check chat deltas from C++ autoparser — when active, the raw
		// message is cleared and content/tool calls arrive via ChatDeltas.
		if len(chatDeltas) > 0 {
			deltaContent := functions.ContentFromChatDeltas(chatDeltas)
			deltaToolCalls := functions.ToolCallsFromChatDeltas(chatDeltas)

			// Emit text content from ChatDeltas only when the tokenCallback
			// didn't already stream it (autoparser clears raw text, so
			// accumulatedContent will be empty in that case).
			if deltaContent != "" && !inToolCall && accumulatedContent.Len() == 0 {
				sendAnthropicSSE(c, schema.AnthropicStreamEvent{
					Type:  "content_block_delta",
					Index: intPtr(0),
					Delta: &schema.AnthropicStreamDelta{
						Type: "text_delta",
						Text: deltaContent,
					},
				})
			}

			if len(deltaToolCalls) > 0 && len(collectedToolCalls) == 0 && validateCalls {
				dc := functions.DropContext{Model: cfg.Name, Source: functions.DropSourceAutoparser, Ended: functions.DropEnded(tokenUsage.Completion, &input.MaxTokens)}
				valid, dropped := functions.SplitFuncCallsFor(dc, deltaToolCalls, funcs, "", serverSideTool(mcpExecutor))
				deltaToolCalls = valid
				if len(dropped) > 0 && len(valid) == 0 && !inToolCall {
					// Every call was dropped (no declared tool): with no text
					// in the block, say the tool is not available.
					if strings.TrimSpace(deltaContent) == "" && strings.TrimSpace(accumulatedContent.String()) == "" {
						sendAnthropicSSE(c, schema.AnthropicStreamEvent{
							Type:  "content_block_delta",
							Index: intPtr(0),
							Delta: &schema.AnthropicStreamDelta{
								Type: "text_delta",
								Text: functions.UnavailableToolText(dropped),
							},
						})
					}
				}
			}

			// Emit tool_use blocks from ChatDeltas, preceded by a fully-closed
			// thinking block when reasoning is present (Anthropic ordering:
			// thinking is streamed and closed before any tool_use starts).
			if len(deltaToolCalls) > 0 && len(collectedToolCalls) == 0 {
				collectedToolCalls = deltaToolCalls

				if !inToolCall && currentBlockIndex == 0 {
					sendAnthropicSSE(c, schema.AnthropicStreamEvent{
						Type:  "content_block_stop",
						Index: intPtr(currentBlockIndex),
					})
					currentBlockIndex++
					inToolCall = true
				}

				seq := anthropicStreamSequence(streamInput{
					reasoningDeltas: []string{functions.ReasoningFromChatDeltas(chatDeltas)},
					thinkingEnabled: thinkingEnabled,
					toolCalls:       funcResultsToToolCalls(deltaToolCalls),
					startIndex:      currentBlockIndex,
					id:              id,
				})
				for _, ev := range seq {
					sendAnthropicSSE(c, ev)
					// Each content block ends with exactly one content_block_stop,
					// so advance the running index in lockstep with the sequencer.
					if ev.Type == "content_block_stop" {
						currentBlockIndex++
					}
				}
				toolCallsEmitted += len(deltaToolCalls)
			}
		}

		// MCP streaming tool execution: if we collected MCP tool calls, execute and loop
		if hasMCPTools && len(collectedToolCalls) > 0 {
			var hasMCPCalls bool
			for _, tc := range collectedToolCalls {
				if mcpExecutor != nil && mcpExecutor.IsTool(tc.Name) {
					hasMCPCalls = true
					break
				}
			}
			if hasMCPCalls {
				// Append assistant message with tool_calls
				assistantMsg := schema.Message{
					Role:    "assistant",
					Content: accumulatedContent.String(),
				}
				for i, tc := range collectedToolCalls {
					toolCallID := tc.ID
					if toolCallID == "" {
						toolCallID = fmt.Sprintf("toolu_%s_%d", id, i)
					}
					assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, schema.ToolCall{
						Index: i,
						ID:    toolCallID,
						Type:  "function",
						FunctionCall: schema.FunctionCall{
							Name:      tc.Name,
							Arguments: tc.Arguments,
						},
					})
				}
				openAIReq.Messages = append(openAIReq.Messages, assistantMsg)

				// Execute MCP tool calls
				for _, tc := range assistantMsg.ToolCalls {
					if mcpExecutor == nil || !mcpExecutor.IsTool(tc.FunctionCall.Name) {
						continue
					}
					xlog.Debug("Executing MCP tool (Anthropic stream)", "tool", tc.FunctionCall.Name, "iteration", mcpIteration)
					toolResult, toolErr := mcpExecutor.ExecuteTool(
						c.Request().Context(), tc.FunctionCall.Name, tc.FunctionCall.Arguments,
					)
					if toolErr != nil {
						xlog.Error("MCP tool execution failed", "tool", tc.FunctionCall.Name, "error", toolErr)
						toolResult = fmt.Sprintf("Error: %v", toolErr)
					}
					openAIReq.Messages = append(openAIReq.Messages, schema.Message{
						Role:          "tool",
						Content:       toolResult,
						StringContent: toolResult,
						ToolCallID:    tc.ID,
						Name:          tc.FunctionCall.Name,
					})
				}

				xlog.Debug("Anthropic MCP streaming tools executed, re-running inference", "iteration", mcpIteration)
				continue // next MCP iteration
			}
		}

		// Automatic tool parsing fallback for streaming: when no tools were requested
		// but the model emitted tool call markup, parse and emit as tool_use blocks.
		if !shouldUseFn && cfg.FunctionsConfig.AutomaticToolParsingFallback && accumulatedContent.Len() > 0 && toolCallsEmitted == 0 {
			parsed := functions.ParseFunctionCall(accumulatedContent.String(), cfg.FunctionsConfig)
			if len(parsed) > 0 {
				// Close the text content block.
				sendAnthropicSSE(c, schema.AnthropicStreamEvent{
					Type:  "content_block_stop",
					Index: intPtr(currentBlockIndex),
				})
				currentBlockIndex++
				inToolCall = true

				for i, fc := range parsed {
					toolCallID := fc.ID
					if toolCallID == "" {
						toolCallID = fmt.Sprintf("toolu_%s_%d", id, i)
					}
					sendAnthropicSSE(c, schema.AnthropicStreamEvent{
						Type:  "content_block_start",
						Index: intPtr(currentBlockIndex),
						ContentBlock: &schema.AnthropicContentBlock{
							Type: "tool_use",
							ID:   toolCallID,
							Name: fc.Name,
						},
					})
					sendAnthropicSSE(c, schema.AnthropicStreamEvent{
						Type:  "content_block_delta",
						Index: intPtr(currentBlockIndex),
						Delta: &schema.AnthropicStreamDelta{
							Type:        "input_json_delta",
							PartialJSON: anthropicInputJSON(fc.Arguments),
						},
					})
					sendAnthropicSSE(c, schema.AnthropicStreamEvent{
						Type:  "content_block_stop",
						Index: intPtr(currentBlockIndex),
					})
					currentBlockIndex++
					toolCallsEmitted++
				}
			}
		}

		// No MCP tools to execute, close the text content block.
		if !inToolCall {
			sendAnthropicSSE(c, schema.AnthropicStreamEvent{
				Type:  "content_block_stop",
				Index: intPtr(0),
			})
		}

		stopReason := "end_turn"
		if toolCallsEmitted > 0 {
			stopReason = "tool_use"
		}
		stopReason = budgetStopReason(stopReason, tokenUsage.Completion, input.MaxTokens)

		sendAnthropicSSE(c, schema.AnthropicStreamEvent{
			Type: "message_delta",
			Delta: &schema.AnthropicStreamDelta{
				StopReason: &stopReason,
			},
			Usage: &schema.AnthropicUsage{
				OutputTokens: tokenUsage.Completion,
			},
		})

		sendAnthropicSSE(c, schema.AnthropicStreamEvent{
			Type: "message_stop",
		})

		middleware.StampUsage(c, input.Model, tokenUsage.Prompt, tokenUsage.Completion)

		return nil
	} // end MCP iteration loop

	// Safety fallback
	sendAnthropicSSE(c, schema.AnthropicStreamEvent{
		Type: "message_stop",
	})
	return nil
}

// buildParams carries the pieces of an assistant turn that become Anthropic
// content blocks. It exists so the block-assembly logic is unit-testable in
// isolation from the HTTP handler.
type buildParams struct {
	reasoning       string
	thinkingEnabled bool
	text            string
	toolCalls       []schema.ToolCall
	id              string
}

// syntheticThinkingSignature returns an opaque, non-cryptographic signature so
// Anthropic SDK clients round-trip the thinking block. Local models have no
// real signature; this marker is accepted-but-ignored on the way back in.
func syntheticThinkingSignature() string { return "localai" }

// buildAnthropicContentBlocks assembles the content blocks for a non-streaming
// assistant turn. When thinking is enabled and reasoning is present, a thinking
// block is prepended before text and tool_use blocks (Anthropic ordering).
func buildAnthropicContentBlocks(p buildParams) []schema.AnthropicContentBlock {
	var blocks []schema.AnthropicContentBlock
	if p.thinkingEnabled && p.reasoning != "" {
		blocks = append(blocks, schema.AnthropicContentBlock{
			Type:      "thinking",
			Thinking:  p.reasoning,
			Signature: syntheticThinkingSignature(),
		})
	}
	if p.text != "" {
		blocks = append(blocks, schema.AnthropicContentBlock{Type: "text", Text: p.text})
	}
	for i, tc := range p.toolCalls {
		var inputArgs map[string]any
		if err := json.Unmarshal([]byte(tc.FunctionCall.Arguments), &inputArgs); err != nil || inputArgs == nil {
			inputArgs = map[string]any{"raw": tc.FunctionCall.Arguments}
		}
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("toolu_%s_%d", p.id, i)
		}
		blocks = append(blocks, schema.AnthropicContentBlock{
			Type: "tool_use", ID: id, Name: tc.FunctionCall.Name, Input: inputArgs,
		})
	}
	return blocks
}

// anthropicInputJSON returns arguments as the JSON object a tool_use input
// must be. Arguments that are not a JSON object (a call returned to the
// client although they did not fit its schema) are wrapped as {"raw": ...},
// as the non-streaming response does; an object, or an empty string, is
// returned unchanged.
func anthropicInputJSON(arguments string) string {
	if strings.TrimSpace(arguments) == "" {
		return arguments
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(arguments), &obj); err == nil && obj != nil {
		return arguments
	}
	b, err := json.Marshal(map[string]any{"raw": arguments})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// funcResultsToToolCalls adapts the parser's FuncCallResults into schema
// ToolCalls so the pure block builders operate on one tool-call shape.
func funcResultsToToolCalls(results []functions.FuncCallResults) []schema.ToolCall {
	out := make([]schema.ToolCall, len(results))
	for i, r := range results {
		out[i] = schema.ToolCall{
			ID:           r.ID,
			Type:         "function",
			FunctionCall: schema.FunctionCall{Name: r.Name, Arguments: r.Arguments},
		}
	}
	return out
}

// streamInput carries the reasoning deltas and tool calls for one streaming
// assistant turn. startIndex and id let the pure sequencer be wired into the
// live loop, which already owns a running block index.
type streamInput struct {
	reasoningDeltas []string
	thinkingEnabled bool
	toolCalls       []schema.ToolCall
	startIndex      int
	id              string
}

// anthropicStreamSequence produces the ordered stream events for a thinking
// block followed by tool_use blocks. Per the Anthropic spec the thinking block
// is fully streamed and closed (content_block_stop) before any tool_use block
// starts. Kept pure so ordering is unit-testable without an HTTP stream.
func anthropicStreamSequence(in streamInput) []schema.AnthropicStreamEvent {
	var events []schema.AnthropicStreamEvent
	idx := in.startIndex

	if in.thinkingEnabled && strings.Join(in.reasoningDeltas, "") != "" {
		events = append(events, schema.AnthropicStreamEvent{
			Type:         "content_block_start",
			Index:        intPtr(idx),
			ContentBlock: &schema.AnthropicContentBlock{Type: "thinking"},
		})
		for _, d := range in.reasoningDeltas {
			if d == "" {
				continue
			}
			events = append(events, schema.AnthropicStreamEvent{
				Type:  "content_block_delta",
				Index: intPtr(idx),
				Delta: &schema.AnthropicStreamDelta{Type: "thinking_delta", Thinking: d},
			})
		}
		events = append(events, schema.AnthropicStreamEvent{
			Type:  "content_block_delta",
			Index: intPtr(idx),
			Delta: &schema.AnthropicStreamDelta{Type: "signature_delta", Signature: syntheticThinkingSignature()},
		})
		events = append(events, schema.AnthropicStreamEvent{
			Type:  "content_block_stop",
			Index: intPtr(idx),
		})
		idx++
	}

	for i, tc := range in.toolCalls {
		toolID := tc.ID
		if toolID == "" {
			toolID = fmt.Sprintf("toolu_%s_%d", in.id, i)
		}
		events = append(events, schema.AnthropicStreamEvent{
			Type:         "content_block_start",
			Index:        intPtr(idx),
			ContentBlock: &schema.AnthropicContentBlock{Type: "tool_use", ID: toolID, Name: tc.FunctionCall.Name},
		})
		events = append(events, schema.AnthropicStreamEvent{
			Type:  "content_block_delta",
			Index: intPtr(idx),
			Delta: &schema.AnthropicStreamDelta{Type: "input_json_delta", PartialJSON: anthropicInputJSON(tc.FunctionCall.Arguments)},
		})
		events = append(events, schema.AnthropicStreamEvent{
			Type:  "content_block_stop",
			Index: intPtr(idx),
		})
		idx++
	}

	return events
}

// budgetStopReason reports "max_tokens" instead of "end_turn" when the
// generation used up the request's max_tokens, mirroring the "length"
// finish_reason of the OpenAI endpoint. tool_use is left as is.
func budgetStopReason(stopReason string, completionTokens, maxTokens int) string {
	if stopReason == "end_turn" && maxTokens > 0 && completionTokens >= maxTokens {
		return "max_tokens"
	}
	return stopReason
}

func convertFuncsToOpenAITools(funcs functions.Functions) []functions.Tool {
	tools := make([]functions.Tool, len(funcs))
	for i, f := range funcs {
		tools[i] = functions.Tool{Type: "function", Function: f}
	}
	return tools
}

func intPtr(i int) *int { return &i }

func sendAnthropicSSE(c echo.Context, event schema.AnthropicStreamEvent) {
	if err := sse.WriteEvent(c.Response().Writer, event.Type, event); errors.Is(err, sse.ErrEncode) {
		xlog.Error("Failed to marshal SSE event", "error", err)
		return
	}
	c.Response().Flush()
}

func sendAnthropicError(c echo.Context, statusCode int, errorType, message string) error {
	resp := schema.AnthropicErrorResponse{
		Type: "error",
		Error: schema.AnthropicError{
			Type:    errorType,
			Message: message,
		},
	}
	return c.JSON(statusCode, resp)
}

// convertAnthropicToOpenAIMessages maps Anthropic messages to OpenAI ones. The
// tool_result blocks of a user message become "tool" messages, so that the
// model can tell the output of a tool from what the user says next.
//
// Only user messages carry images to the backend, so the ones a tool returns go
// in the user message that follows its result. The backend gathers the images of
// the whole conversation in the last user message: each result therefore names
// its images by their position among all of them, and that message lists where
// each one comes from.
func convertAnthropicToOpenAIMessages(input *schema.AnthropicRequest) []schema.Message {
	return convertAnthropicMessages(input, false)
}

// convertAnthropicMessages converts the conversation. With inlineImages the
// images a tool returned stay in its result; otherwise they go in the user
// message after it, for a backend that only takes images from user messages.
func convertAnthropicMessages(input *schema.AnthropicRequest, inlineImages bool) []schema.Message {
	var messages []schema.Message
	// Tool names by call ID: a tool_result block only carries the ID.
	toolNames := map[string]string{}
	toolCallTexts := map[string]string{}
	// Where each image of the conversation comes from, in order.
	var imageSources []string
	hasToolImages := false

	// Add system message if present
	if input.System != "" {
		sysStr := string(input.System)
		messages = append(messages, schema.Message{
			Role:          "system",
			StringContent: sysStr,
			Content:       sysStr,
		})
	}

	// Convert Anthropic messages to OpenAI format
	for _, msg := range input.Messages {
		openAIMsg := schema.Message{
			Role: msg.Role,
		}

		// Handle content (can be string or array of content blocks)
		switch content := anthropicContentBlocks(msg.Content).(type) {
		case string:
			openAIMsg.StringContent = content
			openAIMsg.Content = content
		case []any:
			// Handle array of content blocks
			var textContent string
			var stringImages []string
			var toolCalls []schema.ToolCall
			var toolResults []schema.Message
			toolImages := false
			toolCallIndex := 0

			for _, block := range content {
				if blockMap, ok := block.(map[string]any); ok {
					blockType, _ := blockMap["type"].(string)
					switch blockType {
					case "text":
						if text, ok := blockMap["text"].(string); ok {
							textContent += text
						}
					case "thinking":
						// Anthropic interleaved thinking: preserve the model's reasoning so it
						// survives the tool-result loop. Signature is Anthropic-cloud specific;
						// for local models we read but do not validate it.
						if thinking, ok := blockMap["thinking"].(string); ok && thinking != "" {
							combined := thinking
							if openAIMsg.Reasoning != nil {
								combined = *openAIMsg.Reasoning + thinking
							}
							openAIMsg.Reasoning = &combined
						}
					case "image":
						if dataURI, ok := anthropicImageDataURI(blockMap); ok {
							stringImages = append(stringImages, dataURI)
							imageSources = append(imageSources, "sent by the user")
						}
					case "tool_use":
						// Convert tool_use to ToolCall format
						toolID, _ := blockMap["id"].(string)
						toolName, _ := blockMap["name"].(string)
						toolInput := blockMap["input"]
						toolNames[toolID] = toolName

						// Serialize input to JSON string
						inputJSON, err := json.Marshal(toolInput)
						if err != nil {
							xlog.Warn("Failed to marshal tool input", "error", err)
							inputJSON = []byte("{}")
						}
						toolCallTexts[toolID] = toolName + " " + truncateRunes(string(inputJSON), maxImageSourceRunes)

						toolCalls = append(toolCalls, schema.ToolCall{
							Index: toolCallIndex,
							ID:    toolID,
							Type:  "function",
							FunctionCall: schema.FunctionCall{
								Name:      toolName,
								Arguments: string(inputJSON),
							},
						})
						toolCallIndex++
					case "tool_result":
						toolUseID, _ := blockMap["tool_use_id"].(string)
						isError := false
						if value, ok := blockMap["is_error"].(bool); ok {
							isError = value
						} else if isErrorPtr, ok := blockMap["is_error"].(*bool); ok && isErrorPtr != nil {
							isError = *isErrorPtr
						}

						var resultText string
						var resultImages []string
						if resultContent, ok := blockMap["content"]; ok {
							switch rc := anthropicContentBlocks(resultContent).(type) {
							case string:
								resultText = rc
							case []any:
								// Array of content blocks
								for _, cb := range rc {
									if cbMap, ok := cb.(map[string]any); ok {
										switch cbMap["type"] {
										case "text":
											if text, ok := cbMap["text"].(string); ok {
												resultText += text
											}
										case "image":
											if dataURI, ok := anthropicImageDataURI(cbMap); ok {
												resultImages = append(resultImages, dataURI)
											}
										}
									}
								}
							}
						}

						if isError {
							resultText = "Error: " + resultText
						}
						if msg.Role == "user" {
							result := schema.Message{
								Role:       "tool",
								Name:       toolNames[toolUseID],
								ToolCallID: toolUseID,
							}
							if inlineImages {
								result.StringImages = resultImages
								resultImages = nil
							}
							for _, image := range resultImages {
								toolImages = true
								stringImages = append(stringImages, image)
								imageSources = append(imageSources, toolCallTexts[toolUseID])
								if resultText != "" {
									resultText += "\n"
								}
								resultText += fmt.Sprintf("[Image %d of the conversation, attached to a user message below]", len(imageSources))
							}
							result.Content = resultText
							result.StringContent = resultText
							toolResults = append(toolResults, result)
						}
					}
				}
			}

			// The results answer the previous assistant message, so they go
			// before whatever else the user message carries.
			messages = append(messages, toolResults...)
			if len(toolResults) > 0 && textContent == "" && len(stringImages) == 0 {
				continue
			}

			hasToolImages = hasToolImages || toolImages
			if toolImages && textContent == "" {
				textContent = "[Images returned by the tools]"
			}

			openAIMsg.StringContent = textContent
			openAIMsg.Content = textContent
			openAIMsg.StringImages = stringImages

			// Add tool calls if present
			if len(toolCalls) > 0 {
				openAIMsg.ToolCalls = toolCalls
			}
		}

		messages = append(messages, openAIMsg)
	}

	if hasToolImages {
		listImageSources(messages, imageSources)
	}
	if inlineImages {
		sortToolResults(messages)
	}

	return messages
}

// sortToolResults puts each run of tool results in the order of the calls it
// answers. Chat templates may do it on their own, and then the images, which
// reach the model in the order of the messages, would change places.
func sortToolResults(messages []schema.Message) {
	position := map[string]int{}
	for i := 0; i < len(messages); i++ {
		if messages[i].Role != "tool" {
			if messages[i].Role == "assistant" {
				position = map[string]int{}
				for n, call := range messages[i].ToolCalls {
					position[call.ID] = n
				}
			}
			continue
		}
		start, known := i, true
		for ; i < len(messages) && messages[i].Role == "tool"; i++ {
			_, ok := position[messages[i].ToolCallID]
			known = known && ok
		}
		if run := messages[start:i]; known {
			sort.SliceStable(run, func(a, b int) bool {
				return position[run[a].ToolCallID] < position[run[b].ToolCallID]
			})
		}
		i--
	}
}

// maxImageSourceRunes bounds how much of a tool call's input names its images.
const maxImageSourceRunes = 200

// listImageSources ends the last user message, the one the backend attaches
// every image to, with where each of them comes from.
func listImageSources(messages []schema.Message, sources []string) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		var list strings.Builder
		list.WriteString("[Images of the conversation, in order:")
		for n, source := range sources {
			fmt.Fprintf(&list, "\nImage %d: %s", n+1, source)
		}
		list.WriteString("]")

		text := list.String()
		if messages[i].StringContent != "" {
			text = messages[i].StringContent + "\n" + text
		}
		messages[i].StringContent = text
		messages[i].Content = text
		return
	}
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// anthropicImageDataURI returns the base64 image of an image block as a data URI.
func anthropicImageDataURI(block map[string]any) (string, bool) {
	source, ok := block["source"].(map[string]any)
	if !ok || source["type"] != "base64" {
		return "", false
	}
	data, ok := source["data"].(string)
	if !ok {
		return "", false
	}
	mediaType, _ := source["media_type"].(string)
	return fmt.Sprintf("data:%s;base64,%s", mediaType, data), true
}

// convertAnthropicTools converts Anthropic tools to internal Functions format
func convertAnthropicTools(input *schema.AnthropicRequest, cfg *config.ModelConfig) (functions.Functions, bool) {
	if len(input.Tools) == 0 {
		return nil, false
	}

	var funcs functions.Functions
	for _, tool := range input.Tools {
		f := functions.Function{
			Name:           tool.Name,
			Description:    tool.Description,
			Parameters:     tool.InputSchema,
			ParameterOrder: tool.ParameterOrder,
		}
		funcs = append(funcs, f)
	}

	switch mode, name := anthropicToolChoice(input.ToolChoice); mode {
	case "any":
		cfg.SetFunctionCallString("required")
	case "none":
		return nil, false
	case "tool":
		if name != "" {
			cfg.SetFunctionCallNameString(name)
		}
	}

	return funcs, len(funcs) > 0 && cfg.ShouldUseFunctions()
}

// anthropicToolChoice reads an Anthropic tool_choice, an object such as
// {"type": "any"} or {"type": "tool", "name": "get_weather"}. The bare
// strings "auto", "any" and "none" are accepted too.
func anthropicToolChoice(toolChoice any) (mode, name string) {
	switch tc := toolChoice.(type) {
	case string:
		mode = tc
	case map[string]any:
		mode, _ = tc["type"].(string)
		name, _ = tc["name"].(string)
	}
	return mode, name
}

// openAIToolChoice translates an Anthropic tool_choice into the OpenAI form
// the backends read. Passing the Anthropic object through is not neutral:
// the llama.cpp backend turns any object tool_choice into "required", so
// {"type": "auto"} and {"type": "none"} would force a tool call.
func openAIToolChoice(toolChoice any) any {
	switch mode, name := anthropicToolChoice(toolChoice); mode {
	case "auto", "none":
		return mode
	case "any":
		return "required"
	case "tool":
		if name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return nil
}

// forwardCloudProxyAnthropicViaBackend marshals the Anthropic request,
// and hands the body off to the cloud-proxy gRPC backend. Model swap +
// upstream auth headers are applied inside the backend. Request-side PII
// redaction already ran in the middleware; the response is forwarded
// unmodified.
func forwardCloudProxyAnthropicViaBackend(c echo.Context, cfg *config.ModelConfig, input *schema.AnthropicRequest, ml *model.ModelLoader, appConfig *config.ApplicationConfig) error {
	body, err := json.Marshal(input)
	if err != nil {
		return sendAnthropicError(c, 400, "invalid_request_error", "cloudproxy: marshal request: "+err.Error())
	}
	return cloudproxy.ForwardViaBackend(c, cfg, body, ml, appConfig)
}

// anthropicContentBlocks normalizes typed blocks without a JSON round trip or
// mutating the caller's payload. Both representations use the same conversion.
func anthropicContentBlocks(content any) any {
	blocks, ok := content.([]schema.AnthropicContentBlock)
	if !ok {
		return content
	}
	result := make([]any, 0, len(blocks))
	for _, b := range blocks {
		m := map[string]any{"type": b.Type, "text": b.Text, "thinking": b.Thinking, "id": b.ID, "name": b.Name, "input": b.Input, "tool_use_id": b.ToolUseID, "content": b.Content, "is_error": b.IsError}
		if b.Source != nil {
			m["source"] = map[string]any{"type": b.Source.Type, "media_type": b.Source.MediaType, "data": b.Source.Data}
		}
		result = append(result, m)
	}
	return result
}

// serverSideTool reports the tools LocalAI runs itself through exec, whose
// calls tool-call validation leaves to the executor.
func serverSideTool(exec mcpTools.ToolExecutor) func(string) bool {
	if exec == nil {
		return nil
	}
	return exec.IsTool
}
