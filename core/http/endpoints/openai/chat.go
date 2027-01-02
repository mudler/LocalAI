package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/priority"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	"github.com/mudler/LocalAI/pkg/functions"
	reason "github.com/mudler/LocalAI/pkg/reasoning"

	"github.com/mudler/LocalAI/core/templates"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// messageText returns the textual content of a message, preferring the
// middleware-populated StringContent and falling back to a string Content.
func messageText(m schema.Message) string {
	if m.StringContent != "" {
		return m.StringContent
	}
	if s, ok := m.Content.(string); ok {
		return s
	}
	return ""
}

// hasSystemMessage reports whether the message slice already contains a
// non-empty system-role message — used to avoid clobbering a caller-supplied
// system prompt when the LocalAI Assistant modality is on. Empty / whitespace
// system turns (historically sent by the web Chat UI) are ignored so they do
// not suppress the model config system_prompt.
func hasSystemMessage(messages []schema.Message) bool {
	for _, m := range messages {
		if m.Role == "system" && strings.TrimSpace(messageText(m)) != "" {
			return true
		}
	}
	return false
}

// withConfiguredSystemPrompt prepends the model's system_prompt (date and time
// placeholders expanded for now) when the model uses the tokenizer template and
// the request brought no system turn of its own.
func withConfiguredSystemPrompt(messages []schema.Message, config *config.ModelConfig, now time.Time) []schema.Message {
	if !config.TemplateConfig.UseTokenizerTemplate || config.SystemPrompt == "" || hasSystemMessage(messages) {
		return messages
	}
	prompt := config.RenderedSystemPrompt(now)
	return append([]schema.Message{{Role: "system", Content: prompt, StringContent: prompt}}, messages...)
}

// stripEmptySystemMessages drops system-role messages whose content is empty
// or whitespace-only. An explicit blank system turn would otherwise satisfy
// tokenizer chat templates' `messages[0].role == "system"` check and suppress
// both the model's configured system_prompt and any template default.
func stripEmptySystemMessages(messages []schema.Message) []schema.Message {
	out := messages[:0:0]
	for _, m := range messages {
		if m.Role == "system" && strings.TrimSpace(messageText(m)) == "" {
			continue
		}
		out = append(out, m)
	}
	return out
}

// normalizeLateSystemMessages handles system-role messages that appear after the
// leading system block, according to template.system_messages_after_first:
// "merge" folds them into the first system message (created if absent), "user"
// forwards them as user-role turns at their original position. Any other value
// returns the messages unchanged. Needed for tokenizer templates that reject
// late system turns (Qwen3.8: "System message must be at the beginning") while
// agent frameworks append instructions mid-conversation.
func normalizeLateSystemMessages(messages []schema.Message, mode string) []schema.Message {
	if mode != "merge" && mode != "user" {
		return messages
	}
	lead := 0
	for lead < len(messages) && messages[lead].Role == "system" {
		lead++
	}
	late := false
	for _, m := range messages[lead:] {
		if m.Role == "system" {
			late = true
			break
		}
	}
	if !late {
		return messages
	}
	out := make([]schema.Message, 0, len(messages)+1)
	out = append(out, messages[:lead]...)
	if mode == "merge" && lead == 0 {
		out = append(out, schema.Message{Role: "system"})
	}
	for _, m := range messages[lead:] {
		if m.Role != "system" {
			out = append(out, m)
			continue
		}
		text := strings.TrimSpace(messageText(m))
		if text == "" {
			continue
		}
		switch mode {
		case "merge":
			first := &out[0]
			joined := strings.TrimSpace(messageText(*first))
			if joined != "" {
				joined += "\n\n"
			}
			joined += text
			first.Content = joined
			first.StringContent = joined
		case "user":
			m.Role = "user"
			m.Content = text
			m.StringContent = text
			out = append(out, m)
		}
	}
	return out
}

// mergeToolCallDeltas merges streaming tool call deltas into complete tool calls.
// In SSE streaming, a single tool call arrives as multiple chunks sharing the same Index:
// the first chunk carries the ID, Type, and Name; subsequent chunks append to Arguments.
func mergeToolCallDeltas(existing []schema.ToolCall, deltas []schema.ToolCall) []schema.ToolCall {
	byIndex := make(map[int]int, len(existing)) // tool call Index -> position in slice
	for i, tc := range existing {
		byIndex[tc.Index] = i
	}
	for _, d := range deltas {
		pos, found := byIndex[d.Index]
		if !found {
			byIndex[d.Index] = len(existing)
			existing = append(existing, d)
			continue
		}
		// Merge into existing entry
		tc := &existing[pos]
		if d.ID != "" {
			tc.ID = d.ID
		}
		if d.Type != "" {
			tc.Type = d.Type
		}
		if d.FunctionCall.Name != "" {
			tc.FunctionCall.Name = d.FunctionCall.Name
		}
		tc.FunctionCall.Arguments += d.FunctionCall.Arguments
	}
	return existing
}

// applyAutoparserOverride replaces the Go-side reasoning-extraction result with
// the C++ autoparser's classified ChatDeltas when those deltas contain
// actionable content or reasoning. It preserves the original logprobs.
//
// When the autoparser did not classify any reasoning (deltaReasoning == "") but
// deltaContent still carries an unparsed reasoning tag pair (e.g. the
// non-jinja "pure content" fallback path on a <think> model — issue #9985),
// the Go-side reasoning extractor is run on deltaContent as a defensive
// fallback so <think>…</think> blocks do not leak into the OpenAI `content`
// field.
func applyAutoparserOverride(
	chatDeltas []*pb.ChatDelta,
	thinkingStartToken string,
	reasoningConfig reason.Config,
	existing []schema.Choice,
) []schema.Choice {
	// With n > 1 each choice comes from its own completion, and chatDeltas
	// holds only the last one's. Override every choice with the deltas of
	// the completion it came from, keeping one choice per completion.
	if len(existing) > 1 {
		out := make([]schema.Choice, len(existing))
		for i, ch := range existing {
			out[i] = ch
			if o, ok := autoparserChoice(ch.ChatDeltas, thinkingStartToken, reasoningConfig); ok {
				o.Index = ch.Index
				if ch.FinishReason != nil {
					o.FinishReason = ch.FinishReason
				}
				o.Logprobs = ch.Logprobs
				out[i] = o
			}
		}
		return out
	}
	newChoice, ok := autoparserChoice(chatDeltas, thinkingStartToken, reasoningConfig)
	if !ok {
		return existing
	}
	if len(existing) > 0 && existing[0].Logprobs != nil {
		newChoice.Logprobs = existing[0].Logprobs
	}
	return []schema.Choice{newChoice}
}

// autoparserChoice builds the choice of one completion from its autoparser
// deltas. It reports false when the deltas carry no content or reasoning.
func autoparserChoice(
	chatDeltas []*pb.ChatDelta,
	thinkingStartToken string,
	reasoningConfig reason.Config,
) (schema.Choice, bool) {
	if len(chatDeltas) == 0 {
		return schema.Choice{}, false
	}
	deltaContent := functions.ContentFromChatDeltas(chatDeltas)
	deltaReasoning := functions.ReasoningFromChatDeltas(chatDeltas)
	if deltaContent == "" && deltaReasoning == "" {
		return schema.Choice{}, false
	}
	// Fallback for non-jinja models (issue #9985): when the C++ autoparser
	// did not classify reasoning but the raw content still contains a known
	// reasoning tag pair, run Go-side extraction on the content so that the
	// <think>…</think> block does not leak into the OpenAI `content` field.
	// When the autoparser DID populate ReasoningContent, leave its
	// content/reasoning split alone — trust the parser. We replace
	// deltaContent unconditionally because ExtractReasoningWithConfig is a
	// no-op when no tag pair matches; this also strips empty thinking
	// blocks like "<think></think>" that some models emit when reasoning
	// is disabled.
	if deltaReasoning == "" && deltaContent != "" {
		// Complete-response extraction: only honor a prefilled <think> start
		// token when deltaContent actually closes the reasoning block. Without
		// it the model answered directly and the whole answer must stay in
		// content rather than be swallowed as unclosed reasoning. See
		// reason.ExtractReasoningComplete.
		deltaReasoning, deltaContent = reason.ExtractReasoningComplete(deltaContent, thinkingStartToken, reasoningConfig)
	}
	xlog.Debug("[ChatDeltas] non-SSE no-tools: overriding result with C++ autoparser deltas",
		"content_len", len(deltaContent), "reasoning_len", len(deltaReasoning))
	stopReason := FinishReasonStop
	message := &schema.Message{Role: "assistant", Content: &deltaContent}
	if deltaReasoning != "" {
		message.Reasoning = &deltaReasoning
	}
	return schema.Choice{FinishReason: &stopReason, Index: 0, Message: message}, true
}

// requestedToolNames names the tools a request already carries, so server-side
// MCP injection does not offer the same tool twice. When a host (e.g. studio)
// executes the tools it sent, running the model-configured server copy as well
// would duplicate the schema sent to the model and race the two executors.
func requestedToolNames(input *schema.OpenAIRequest) map[string]struct{} {
	out := map[string]struct{}{}
	if input == nil {
		return out
	}
	for _, fn := range input.Functions {
		if fn.Name != "" {
			out[fn.Name] = struct{}{}
		}
	}
	for _, tool := range input.Tools {
		if tool.Function.Name != "" {
			out[tool.Function.Name] = struct{}{}
		}
	}
	return out
}

// selectMCPServers returns the MCP servers a chat request enables: the ones
// named in metadata.mcp_servers or, with mcp.auto, every configured server when
// the request names none. mcp.auto exists because plain OpenAI clients cannot
// send that metadata and would otherwise never reach server-side tools. The
// assistant modality brings its own tools and is left alone. autoPermitted is
// consulted only when the automatic path would apply, so plain chat requests
// on models without mcp.auto pay no permission lookup.
func selectMCPServers(cfg *config.ModelConfig, requested []string, assistantMode bool, autoPermitted func() bool) []string {
	if len(requested) > 0 || assistantMode || !cfg.MCP.Auto || !cfg.MCP.HasMCPServers() {
		return requested
	}
	if autoPermitted != nil && !autoPermitted() {
		return requested
	}
	names, err := cfg.MCP.ServerNames()
	if err != nil {
		xlog.Error("Failed to parse MCP config", "error", err)
		return requested
	}
	return names
}

// mcpAutoPermitted reports whether mcp.auto may turn this chat request into a
// server-side MCP request. It applies the same controls as the dedicated MCP
// routes: the instance switch (LOCALAI_DISABLE_MCP) and, when auth is on, the
// caller's "mcp" feature. A denied request is answered as a plain chat rather
// than refused, because the client did not ask for MCP; it only reached a
// model that offers it. Without an auth database only the instance switch
// applies, matching auth.RequireFeature.
func mcpAutoPermitted(c echo.Context, appConfig *config.ApplicationConfig, authDB *gorm.DB) bool {
	if appConfig != nil && appConfig.DisableMCP {
		return false
	}
	if authDB == nil {
		return true
	}
	return auth.HasFeatureAccess(authDB, auth.GetUser(c), auth.FeatureMCP)
}

// dropOfferedTools hides from exec the tools the request already carries, so
// they are neither discovered, recognised nor executed server-side. A request
// that offers no tools gets exec back unchanged.
func dropOfferedTools(exec mcpTools.ToolExecutor, input *schema.OpenAIRequest) mcpTools.ToolExecutor {
	requested := requestedToolNames(input)
	if len(requested) == 0 {
		return exec
	}
	return mcpTools.Only(exec, func(name string) bool {
		_, offered := requested[name]
		return !offered
	})
}

// ChatEndpoint is the OpenAI Completion API endpoint https://platform.openai.com/docs/api-reference/chat/create
// @Summary Generate a chat completions for a given prompt and model.
// @Tags inference
// @Param request body schema.OpenAIRequest true "query params"
// @Success 200 {object} schema.OpenAIResponse "Response"
// @Router /v1/chat/completions [post]
func ChatEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, evaluator *templates.Evaluator, startupOptions *config.ApplicationConfig, agentControl mcpTools.AgentControl, assistantHolder *mcpTools.LocalAIAssistantHolder, addonTools *mcpTools.AddonToolProvider, compressor middleware.ChatCompressor, authDB ...*gorm.DB) echo.HandlerFunc {
	var db *gorm.DB
	if len(authDB) > 0 {
		db = authDB[0]
	}
	return func(c echo.Context) error {
		var textContentToReturn string
		id := uuid.New().String()
		created := int(time.Now().Unix())

		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest)
		if !ok || input.Model == "" {
			return echo.ErrBadRequest
		}

		extraUsage := c.Request().Header.Get("Extra-Usage") != ""

		config, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || config == nil {
			return echo.ErrBadRequest
		}

		// n is optional and 0 means one choice; a negative n would skip the
		// generation loop and answer with no choices at all.
		if input.N < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'n'")
		}

		audioOut, err := resolveAudioOutput(input, config, input.Stream)
		if err != nil {
			return err
		}
		if audioOut != nil {
			input.AudioOutput = audioOut
			applyAudioOutputHints(input, audioOut)
		}

		xlog.Debug("Chat endpoint configuration read", "config", config)

		// Drop blank system turns from the web UI (and similar clients) so they
		// cannot suppress the model YAML system_prompt / tokenizer defaults.
		input.Messages = stripEmptySystemMessages(input.Messages)
		input.Messages = normalizeLateSystemMessages(input.Messages, config.TemplateConfig.SystemMessagesAfterFirst)

		// Tokenizer-template models pass messages through to the backend as-is,
		// so apply the configured system_prompt when the request did not supply
		// one. Go-template models already receive SystemPrompt via PromptTemplateData.
		input.Messages = withConfiguredSystemPrompt(input.Messages, config, time.Now())

		// Cloud-proxy bail. Bypasses the local pipeline (templating,
		// MCP injection, gRPC backend) and forwards via the cloud-
		// proxy backend, which does the outbound HTTP. Request-side PII
		// redaction already ran in the middleware; the response is
		// forwarded unmodified.
		if config.IsCloudProxyBackendPassthrough() {
			if err := middleware.CompressChatRequest(c, compressor); err != nil {
				return err
			}
			return forwardCloudProxyOpenAIViaBackend(c, config, input, ml, startupOptions)
		}

		funcs := input.Functions
		shouldUseFn := len(input.Functions) > 0 && config.ShouldUseFunctions()
		strictMode := false

		// MCP tool injection: when mcp_servers is set in metadata and model has MCP config
		var mcpExecutor mcpTools.ToolExecutor
		// A caller in this process may ask for a plain model call (an add-on
		// running a person's model): then the request reaches no tool on the
		// server, whatever its metadata or the model's mcp.auto say.
		toolsOff := auth.ServerToolsOff(c.Request().Context())
		// The readers below also delete their keys, which must not reach the
		// backend: with tools off they still run and the values are dropped.
		mcpServers := mcpTools.MCPServersFromMetadata(input.Metadata)

		// LocalAI Assistant modality: an admin opted into the in-process MCP
		// admin tool surface. Runs *before* the regular MCP block — when both
		// are set, the assistant tools win (the admin cannot mix them with
		// per-model MCP servers in the same chat session by design).
		assistantMode := mcpTools.LocalAIAssistantFromMetadata(input.Metadata)
		if toolsOff {
			mcpServers, assistantMode = nil, false
		}
		if assistantMode {
			if err := requireAssistantOn(c, startupOptions.Auth.Enabled, startupOptions.DisableChatsLocalAIAdmin); err != nil {
				return err
			}
			if assistantHolder == nil || !assistantHolder.HasTools() {
				return echo.NewHTTPError(http.StatusServiceUnavailable, "LocalAI Assistant is not available on this server")
			}
			// The tools act as the person who asked: a request that the
			// person may not make fails the same way as it does over the API.
			mcpExecutor = mcpTools.AsUser(assistantHolder.Executor(), auth.GetUser(c))
			mcpFuncs, discErr := mcpExecutor.DiscoverTools(c.Request().Context())
			if discErr != nil {
				xlog.Error("Failed to discover LocalAI Assistant tools", "error", discErr)
				return echo.NewHTTPError(http.StatusInternalServerError, "discover assistant tools: "+discErr.Error())
			}
			for _, fn := range mcpFuncs {
				funcs = append(funcs, fn)
				input.Tools = append(input.Tools, functions.Tool{Type: "function", Function: fn})
			}
			shouldUseFn = len(funcs) > 0 && config.ShouldUseFunctions()

			// Prepend the embedded system prompt unless the caller supplied
			// their own system message. Why: the prompt is what teaches the
			// model the safety rules and recipes. If a caller already has a
			// system message they're responsible for keeping the assistant
			// safe, so we leave it alone.
			if !hasSystemMessage(input.Messages) {
				prompt := assistantHolder.SystemPrompt()
				input.Messages = append([]schema.Message{{Role: "system", Content: prompt, StringContent: prompt}}, input.Messages...)
			}

			xlog.Debug("LocalAI Assistant tools injected", "count", len(mcpFuncs))
		}

		if !toolsOff {
			mcpServers = selectMCPServers(config, mcpServers, assistantMode, func() bool {
				return mcpAutoPermitted(c, startupOptions, db)
			})
		}

		// MCP prompt and resource injection (extracted before tool injection)
		mcpPromptName, mcpPromptArgs := mcpTools.MCPPromptFromMetadata(input.Metadata)
		mcpResourceURIs := mcpTools.MCPResourcesFromMetadata(input.Metadata)
		if toolsOff {
			mcpPromptName, mcpPromptArgs, mcpResourceURIs = "", nil, nil
		}

		serverTools := false
		if (len(mcpServers) > 0 || mcpPromptName != "" || len(mcpResourceURIs) > 0) && (config.MCP.Servers != "" || config.MCP.Stdio != "") {
			remote, stdio, mcpErr := config.MCP.MCPConfigFromYAML()
			if mcpErr == nil {
				mcpExecutor = mcpTools.NewToolExecutor(c.Request().Context(), agentControl, config.MCPSessionKey(), remote, stdio, mcpServers)
				mcpExecutor = dropOfferedTools(mcpExecutor, input)

				// Prompt and resource injection (pre-processing step — resolves locally regardless of distributed mode)
				namedSessions, sessErr := mcpTools.NamedSessionsFromMCPConfig(config.MCPSessionKey(), remote, stdio, mcpServers)
				if sessErr == nil && len(namedSessions) > 0 {
					mcpCtx, _ := mcpTools.InjectMCPContext(c.Request().Context(), namedSessions, mcpPromptName, mcpPromptArgs, mcpResourceURIs)
					if mcpCtx != nil {
						input.Messages = append(mcpCtx.PromptMessages, input.Messages...)
						mcpTools.AppendResourceSuffix(input.Messages, mcpCtx.ResourceSuffix)
					}
				}

				// Tool injection via executor
				if mcpExecutor.HasTools() {
					mcpFuncs, discErr := mcpExecutor.DiscoverTools(c.Request().Context())
					if discErr == nil {
						for _, fn := range mcpFuncs {
							funcs = append(funcs, fn)
							input.Tools = append(input.Tools, functions.Tool{Type: "function", Function: fn})
						}
						shouldUseFn = len(funcs) > 0 && config.ShouldUseFunctions()
						serverTools = len(mcpFuncs) > 0
						xlog.Debug("MCP tools injected", "count", len(mcpFuncs), "total_funcs", len(funcs))
					} else {
						xlog.Error("Failed to discover MCP tools", "error", discErr)
					}
				}
			} else {
				xlog.Error("Failed to parse MCP config", "error", mcpErr)
			}
		}

		// Add-on tools: bound to the authenticated principal of this request
		// and served by the host broker. They are added next to the tools
		// above; a surface that is not wired for them answers with a typed
		// error rather than ignoring the opt-in.
		if addonOn, addonIDs := mcpTools.AddonToolsSelectionFromMetadata(input.Metadata); addonOn && !toolsOff {
			if addonTools == nil {
				return mcpTools.RejectAddonTools(c)
			}
			addonExec, addonErr := addonTools.ExecutorForAddons(c, addonIDs)
			if addonErr != nil {
				xlog.Warn("Add-on tools refused", "error", addonErr)
				return mcpTools.AddonToolsHTTPError(addonErr)
			}
			if addonExec.HasTools() {
				addonFuncs, _ := addonExec.DiscoverTools(c.Request().Context())
				for _, fn := range addonFuncs {
					funcs = append(funcs, fn)
					input.Tools = append(input.Tools, functions.Tool{Type: "function", Function: fn})
				}
				shouldUseFn = len(funcs) > 0 && config.ShouldUseFunctions()
				mcpExecutor = mcpTools.CombineExecutors(mcpExecutor, addonExec)
				xlog.Debug("Add-on tools injected", "count", len(addonFuncs))
			}
		}
		hasMCPTools := mcpExecutor != nil && mcpExecutor.HasTools()
		if hasMCPTools {
			// One HTTP response can include several inference calls on different
			// workers. Do not attribute it to the first (or last) tool iteration.
			if holder := distributedhdr.Holder(c.Request().Context()); holder != nil {
				holder.Store("")
				private := distributedhdr.NewHolder()
				c.SetRequest(c.Request().WithContext(distributedhdr.WithHolder(c.Request().Context(), private)))
				input.Context = distributedhdr.WithHolder(input.Context, private)
			}
		}
		// Before compression, which may summarise away numbers the client sent.
		evidence := newEvidenceGate(config, input.Messages)
		stripEvidenceNotes(config.EvidenceCheck(), input.Messages)
		require := newToolRequirement(config, input, serverTools && !assistantMode, shouldUseFn)
		if err := middleware.CompressChatRequest(c, compressor); err != nil {
			return err
		}

		xlog.Debug("Tool call routing decision",
			"shouldUseFn", shouldUseFn,
			"len(input.Functions)", len(input.Functions),
			"len(input.Tools)", len(input.Tools),
			"config.ShouldUseFunctions()", config.ShouldUseFunctions(),
			"config.FunctionToCall()", config.FunctionToCall(),
		)

		for _, f := range input.Functions {
			if f.Strict {
				strictMode = true
				break
			}
		}

		// Allow the user to set custom actions via config file
		// to be "embedded" in each model
		noActionName := "answer"
		noActionDescription := "use this action to answer without performing any action"

		if config.FunctionsConfig.NoActionFunctionName != "" {
			noActionName = config.FunctionsConfig.NoActionFunctionName
		}
		if config.FunctionsConfig.NoActionDescriptionName != "" {
			noActionDescription = config.FunctionsConfig.NoActionDescriptionName
		}

		// If we are using a response format, we need to generate a grammar for it
		responseFormatGrammar := false
		if config.ResponseFormatMap != nil {
			d := schema.ChatCompletionResponseFormat{}
			dat, err := json.Marshal(config.ResponseFormatMap)
			if err != nil {
				return err
			}
			err = json.Unmarshal(dat, &d)
			if err != nil {
				return err
			}

			switch d.Type {
			case "json_object":
				input.Grammar = functions.JSONBNF
				responseFormatGrammar = true
			case "json_schema":
				d := schema.JsonSchemaRequest{}
				dat, err := json.Marshal(config.ResponseFormatMap)
				if err != nil {
					return err
				}
				err = json.Unmarshal(dat, &d)
				if err != nil {
					return err
				}
				fs := &functions.JSONFunctionStructure{
					AnyOf: []functions.Item{d.JsonSchema.Schema},
					Defs:  d.JsonSchema.Schema.Defs,
				}
				g, err := config.SchemaGrammar(*fs)
				if err != nil {
					// Without the grammar the model would answer with
					// unconstrained text, which the client takes for JSON
					// that follows its schema.
					xlog.Error("Failed generating grammar", "error", err)
					return echo.NewHTTPError(http.StatusBadRequest, "response_format: cannot build a grammar from the json_schema: "+err.Error())
				}
				input.Grammar = g
				responseFormatGrammar = true
			}
		}

		// An empty request grammar keeps the one from the model config.
		if input.Grammar != "" {
			config.Grammar = input.Grammar
		}
		// llama.cpp rejects response_format together with tools, so only hand
		// response_format to the backend when the request sends no tools. With
		// tools the Go grammar stays in place, as before.
		config.ResponseFormatGrammar = responseFormatGrammar && len(input.Tools) == 0

		if shouldUseFn {
			xlog.Debug("Response needs to process functions")
		}

		switch {
		// Generates grammar with internal's LocalAI engine. Not for the
		// tagged-xml format: its grammar would force the model to write JSON,
		// and the model writes XML tags.
		case !config.FunctionsConfig.GrammarConfig.NoGrammar && shouldUseFn && !functions.UsesTaggedXML(config.FunctionsConfig):
			noActionGrammar := functions.Function{
				Name:        noActionName,
				Description: noActionDescription,
				Parameters: map[string]any{
					"properties": map[string]any{
						"message": map[string]any{
							"type":        "string",
							"description": "The message to reply the user with",
						},
					},
				},
			}

			// tool_choice "required" names no tool: keep every tool, but leave
			// out the no-action function so the model has to call one of them.
			toolRequired := !config.ShouldCallSpecificFunction() && config.FunctionToCall() == "required"

			// Append the no action function
			if !config.FunctionsConfig.DisableNoAction && !strictMode && !toolRequired {
				if require != nil {
					g, err := config.SchemaGrammar(config.FunctionsConfig.ToJSONStructure(funcs))
					if err == nil {
						require.grammar = g
					} else {
						xlog.Error("Failed generating grammar", "error", err)
					}
				}
				funcs = append(funcs, noActionGrammar)
			}

			// Force picking one of the functions by the request
			if config.ShouldCallSpecificFunction() {
				funcs = funcs.Select(config.FunctionToCall())
			}

			// Update input grammar or json_schema based on use_llama_grammar option
			jsStruct := config.FunctionsConfig.ToJSONStructure(funcs)
			g, err := config.SchemaGrammar(jsStruct)
			if err == nil {
				config.Grammar = g
				config.ResponseFormatGrammar = false
			} else {
				xlog.Error("Failed generating grammar", "error", err)
			}
			if require != nil {
				require.clientGrammar = config.Grammar
			}
		case input.JSONFunctionGrammarObject != nil:
			g, err := config.SchemaGrammar(*input.JSONFunctionGrammarObject)
			if err == nil {
				config.Grammar = g
				config.ResponseFormatGrammar = false
			} else {
				xlog.Error("Failed generating grammar", "error", err)
			}

		default:
			// Force picking one of the functions by the request
			if config.ShouldCallSpecificFunction() {
				funcs = funcs.Select(config.FunctionToCall())
			}
		}

		// process functions if we have any defined or if we have a function call string

		// functions are not supported in stream mode (yet?)
		toStream := input.Stream

		xlog.Debug("Parameters", "config", config)

		var predInput string

		// If we are using the tokenizer template, we don't need to process the messages
		// unless we are processing functions
		if !config.TemplateConfig.UseTokenizerTemplate {
			predInput = evaluator.TemplateMessages(*input, input.Messages, config, funcs, shouldUseFn)

			xlog.Debug("Prompt (after templating)", "prompt", privacy.Redact(c.Request().Context(), predInput))
			if config.Grammar != "" {
				xlog.Debug("Grammar", "grammar", config.Grammar)
			}
		}

		switch {
		case toStream:

			xlog.Debug("Stream request received")
			c.Response().Header().Set("Content-Type", "text/event-stream")
			c.Response().Header().Set("Cache-Control", "no-cache")
			c.Response().Header().Set("Connection", "keep-alive")
			c.Response().Header().Set("X-Correlation-ID", id)
			// The tier that applied, which OpenAI echoes in every chunk.
			serviceTier := priority.Of(input.Context).ServiceTier()

			mcpStreamMaxIterations := 10
			if config.Agent.MaxIterations > 0 {
				mcpStreamMaxIterations = config.Agent.MaxIterations
			}

			for mcpStreamIter := 0; mcpStreamIter <= mcpStreamMaxIterations; mcpStreamIter++ {
				// Re-template on MCP iterations
				if mcpStreamIter > 0 {
					if err := middleware.CompressChatRequest(c, compressor); err != nil {
						fmt.Fprintf(c.Response().Writer, "data: {\"error\":{\"message\":%q,\"type\":\"context_compression_error\"}}\n\n", err.Error())
						fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
						c.Response().Flush()
						return nil
					}
					if !config.TemplateConfig.UseTokenizerTemplate {
						predInput = evaluator.TemplateMessages(*input, input.Messages, config, funcs, shouldUseFn)
						xlog.Debug("MCP stream re-templating", "iteration", mcpStreamIter)
					}
				}
				require.apply(input, config, mcpStreamIter)

				responses := make(chan schema.OpenAIResponse)
				ended := make(chan streamWorkerResult, 1)

				go func() {
					if !shouldUseFn {
						u, err := processStream(predInput, input, config, cl, startupOptions, ml, responses, id, created)
						ended <- streamWorkerResult{usage: u, err: err}
					} else {
						// Only LocalAI's own strict grammar can put the arguments
						// before the function name. With no_grammar the backend
						// parses tool calls itself, so content can stream as usual.
						strictGrammar := strictMode && !config.FunctionsConfig.GrammarConfig.NoGrammar
						u, err := processStreamWithTools(noActionName, strictGrammar, predInput, input, config, cl, startupOptions, ml, responses, id, created, &textContentToReturn, serverSideTool(mcpExecutor))
						ended <- streamWorkerResult{usage: u, err: err}
					}
				}()

				var finalUsage backend.TokenUsage
				// wroteChunk records whether this iteration sent anything. The
				// chunks go to the raw writer, so c.Response().Committed stays
				// false and cannot tell.
				wroteChunk := false
				toolsCalled := false
				var collectedToolCalls []schema.ToolCall
				var collectedContent strings.Builder
				var chunk sseChunkWriter

				// sendChunk writes one chunk without flushing it, and reports
				// whether it wrote anything.
				sendChunk := func(ev schema.OpenAIResponse) (bool, error) {
					if len(ev.Choices) == 0 {
						xlog.Debug("No choices in the response, skipping")
						return false, nil
					}
					if len(ev.Choices[0].Delta.ToolCalls) > 0 {
						toolsCalled = true
						// Collect and merge tool call deltas for MCP execution
						if hasMCPTools {
							collectedToolCalls = mergeToolCallDeltas(collectedToolCalls, ev.Choices[0].Delta.ToolCalls)
						}
					}
					// Extract the raw content delta string once per chunk;
					// both the MCP collector and the PII filter need it
					// and the type-switch is otherwise duplicated.
					var rawContent string
					haveContent := false
					if ev.Choices[0].Delta != nil && ev.Choices[0].Delta.Content != nil {
						switch v := ev.Choices[0].Delta.Content.(type) {
						case string:
							rawContent = v
							haveContent = true
						case *string:
							if v != nil {
								rawContent = *v
								haveContent = true
							}
						}
					}
					// Collect content for MCP conversation history and automatic tool parsing fallback.
					// We collect the RAW (unfiltered) content so the model's tool-call
					// markup keeps parsing correctly even when PII redaction would mask
					// substrings.
					if (hasMCPTools || config.FunctionsConfig.AutomaticToolParsingFallback || evidence != nil) && haveContent {
						collectedContent.WriteString(rawContent)
					}
					// OpenAI echoes the tier that applied in every chunk.
					ev.ServiceTier = serviceTier
					respData, err := chunk.encode(ev)
					if err != nil {
						xlog.Debug("Failed to marshal response", "error", err)
						input.Cancel()
						return false, nil
					}
					xlog.Debug("Sending chunk", "chunk", redactedJSON{ctx: c.Request().Context(), data: chunk.payload()})
					_, err = c.Response().Writer.Write(respData)
					if err != nil {
						xlog.Debug("Sending chunk failed", "error", err)
						input.Cancel()
						return false, err
					}
					wroteChunk = true
					return true, nil
				}

			LOOP:
				for {
					select {
					case <-input.Context.Done():
						// Context was cancelled (client disconnected or request cancelled)
						xlog.Debug("Request context cancelled, stopping stream")
						input.Cancel()
						break LOOP
					case ev := <-responses:
						wrote, err := sendChunk(ev)
						if err != nil {
							return err
						}
						// Write the chunks the worker already has ready, then
						// flush once: each flush is a write to the socket. A
						// chunk that is not ready is not waited for, and the
						// batch is capped so a cancelled request is noticed.
					BATCH:
						for range maxChunksPerFlush {
							select {
							case next, ok := <-responses:
								if !ok {
									break BATCH
								}
								w, err := sendChunk(next)
								if err != nil {
									return err
								}
								wrote = wrote || w
							default:
								break BATCH
							}
						}
						if wrote {
							c.Response().Flush()
						}
					case res := <-ended:
						if res.err == nil {
							finalUsage = res.usage
							break LOOP
						}
						xlog.Error("Stream ended with error", "error", res.err)

						// Nothing was sent yet, so the status line is still
						// open: answer with a real HTTP error instead of an
						// error chunk on a 200 stream. Clients then handle it
						// like the same failure on a non-streaming request.
						if mcpStreamIter == 0 && !wroteChunk {
							h := c.Response().Header()
							h.Del("Content-Type")
							h.Del("Cache-Control")
							h.Del("Connection")
							return backendRequestError(res.err)
						}

						errorResp := schema.ErrorResponse{
							Error: &schema.APIError{
								Message: res.err.Error(),
								Type:    "server_error",
								Code:    "server_error",
							},
						}
						respData, marshalErr := json.Marshal(errorResp)
						if marshalErr != nil {
							xlog.Error("Failed to marshal error response", "error", marshalErr)
							fmt.Fprintf(c.Response().Writer, "data: {\"error\":{\"message\":\"Internal error\",\"type\":\"server_error\"}}\n\n")
						} else {
							fmt.Fprintf(c.Response().Writer, "data: %s\n\n", respData)
						}
						fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
						c.Response().Flush()

						return nil
					}
				}

				// Drain responses channel to unblock the background goroutine if it's
				// still trying to send (e.g., after client disconnect). The goroutine
				// calls close(responses) when done, which terminates the drain.
				if input.Context.Err() != nil {
					go func() {
						for range responses {
						}
					}()
					<-ended
				}

				// MCP streaming tool execution: if we collected MCP tool calls, execute and loop
				if hasMCPTools && toolsCalled && len(collectedToolCalls) > 0 {
					var hasMCPCalls bool
					for _, tc := range collectedToolCalls {
						if mcpExecutor != nil && mcpExecutor.IsTool(tc.FunctionCall.Name) {
							hasMCPCalls = true
							break
						}
					}
					if hasMCPCalls {
						// Append assistant message with tool_calls
						assistantMsg := schema.Message{
							Role:      "assistant",
							Content:   collectedContent.String(),
							ToolCalls: collectedToolCalls,
						}
						input.Messages = append(input.Messages, assistantMsg)

						// Execute MCP tool calls and stream results as tool_result events
						for _, tc := range collectedToolCalls {
							if mcpExecutor == nil || !mcpExecutor.IsTool(tc.FunctionCall.Name) {
								continue
							}
							xlog.Debug("Executing MCP tool (stream)", "tool", tc.FunctionCall.Name, "iteration", mcpStreamIter)
							toolResult, toolErr := mcpExecutor.ExecuteTool(c.Request().Context(), tc.FunctionCall.Name, tc.FunctionCall.Arguments)
							if toolErr != nil {
								xlog.Error("MCP tool execution failed", "tool", tc.FunctionCall.Name, "error", toolErr)
								toolResult = fmt.Sprintf("Error: %v", toolErr)
							} else {
								// A failed call delivers no evidence for the answer.
								evidence.markToolExecuted(toolResult)
							}
							input.Messages = append(input.Messages, schema.Message{
								Role:          "tool",
								Content:       toolResult,
								StringContent: toolResult,
								ToolCallID:    tc.ID,
								Name:          tc.FunctionCall.Name,
							})

							// Stream tool result event to client
							mcpEvent := map[string]any{
								"type":   "mcp_tool_result",
								"name":   tc.FunctionCall.Name,
								"result": toolResult,
							}
							if mcpEventData, err := json.Marshal(mcpEvent); err == nil {
								fmt.Fprintf(c.Response().Writer, "data: %s\n\n", mcpEventData)
								c.Response().Flush()
							}
						}

						xlog.Debug("MCP streaming tools executed, re-running inference", "iteration", mcpStreamIter)
						continue // next MCP stream iteration
					}
				}

				// Automatic tool parsing fallback for streaming: when no tools were
				// requested but the model emitted tool call markup, parse and emit them.
				if !shouldUseFn && config.FunctionsConfig.AutomaticToolParsingFallback && collectedContent.Len() > 0 && !toolsCalled {
					parsed := functions.ParseFunctionCall(collectedContent.String(), config.FunctionsConfig)
					for i, fc := range parsed {
						toolCallID := fc.ID
						if toolCallID == "" {
							toolCallID = id
						}
						toolCallMsg := schema.OpenAIResponse{
							ID:      id,
							Created: created,
							Model:   input.Model,
							Choices: []schema.Choice{{
								Delta: &schema.Message{
									Role: "assistant",
									ToolCalls: []schema.ToolCall{{
										Index: i,
										ID:    toolCallID,
										Type:  "function",
										FunctionCall: schema.FunctionCall{
											Name:      fc.Name,
											Arguments: fc.Arguments,
										},
									}},
								},
								Index: 0,
							}},
							Object:      "chat.completion.chunk",
							ServiceTier: serviceTier,
						}
						respData, _ := json.Marshal(toolCallMsg)
						fmt.Fprintf(c.Response().Writer, "data: %s\n\n", respData)
						c.Response().Flush()
						toolsCalled = true
					}
				}

				// The answer has been streamed already, so the note can only
				// follow it as one more content delta.
				if !toolsCalled {
					if note := evidence.suffix(collectedContent.String()); note != "" {
						noteChunk := schema.OpenAIResponse{
							ID:          id,
							Created:     created,
							Model:       input.Model,
							Choices:     []schema.Choice{{Index: 0, Delta: &schema.Message{Content: &note}}},
							Object:      "chat.completion.chunk",
							ServiceTier: serviceTier,
						}
						noteData, _ := json.Marshal(noteChunk)
						fmt.Fprintf(c.Response().Writer, "data: %s\n\n", noteData)
						c.Response().Flush()
					}
				}

				// No MCP tools to execute, send final stop message
				finishReason := FinishReasonStop
				if toolsCalled && len(input.Tools) > 0 {
					finishReason = FinishReasonToolCalls
				} else if toolsCalled {
					finishReason = FinishReasonFunctionCall
				} else if reachedTokenBudget(finalUsage.Completion, config.Maxtokens) {
					// Generation stopped because it hit the max_tokens ceiling
					// rather than a natural stop — report "length" (issue #9716).
					finishReason = FinishReasonLength
				}

				// Final delta chunk: empty delta with finish_reason set. Per
				// OpenAI streaming spec this chunk does NOT carry usage —
				// the optional trailer (below) does, gated on include_usage.
				resp := &schema.OpenAIResponse{
					ID:      id,
					Created: created,
					Model:   input.Model, // we have to return what the user sent here, due to OpenAI spec.
					Choices: []schema.Choice{
						{
							FinishReason: &finishReason,
							Index:        0,
							Delta:        &schema.Message{},
						},
					},
					Object:      "chat.completion.chunk",
					ServiceTier: serviceTier,
				}
				respData, _ := json.Marshal(resp)

				middleware.StampUsage(c, input.Model, finalUsage.Prompt, finalUsage.Completion)

				fmt.Fprintf(c.Response().Writer, "data: %s\n\n", respData)

				// Trailing usage chunk per OpenAI spec: emit only when the
				// caller opted in via stream_options.include_usage. Shape:
				// {"choices":[],"usage":{...},"object":"chat.completion.chunk",...}
				//
				// finalUsage is the authoritative TokenUsage returned by the
				// worker function (process / processTools) via the `ended`
				// channel. The worker reads it from ComputeChoices' return
				// value, which is the cumulative count produced by the backend
				// over the whole prediction. Issue #9927 was caused by the
				// tools-path worker not surfacing this value at all.
				if input.StreamOptions != nil && input.StreamOptions.IncludeUsage {
					trailerUsage := streamUsageFromTokenUsage(finalUsage, extraUsage)
					trailerUsage.CompressionMeta = middleware.CompressionMetadata(c)
					trailer := streamUsageTrailerJSON(id, input.Model, "chat.completion.chunk", created, trailerUsage, serviceTier)
					_, _ = fmt.Fprintf(c.Response().Writer, "data: %s\n\n", trailer)
				}

				fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
				c.Response().Flush()
				xlog.Debug("Stream ended")
				return nil
			} // end MCP stream iteration loop

			// Safety fallback
			fmt.Fprintf(c.Response().Writer, "data: [DONE]\n\n")
			c.Response().Flush()
			return nil

		// no streaming mode
		default:
			mcpMaxIterations := 10
			if config.Agent.MaxIterations > 0 {
				mcpMaxIterations = config.Agent.MaxIterations
			}

			for mcpIteration := 0; mcpIteration <= mcpMaxIterations; mcpIteration++ {
				// Re-template on each MCP iteration since messages may have changed
				if mcpIteration > 0 {
					if err := middleware.CompressChatRequest(c, compressor); err != nil {
						return err
					}
					if !config.TemplateConfig.UseTokenizerTemplate {
						predInput = evaluator.TemplateMessages(*input, input.Messages, config, funcs, shouldUseFn)
						xlog.Debug("MCP re-templating", "iteration", mcpIteration, "prompt_len", len(predInput))
					}
				}
				require.apply(input, config, mcpIteration)

				// Detect if thinking token is already in prompt or template
				var template string
				if config.TemplateConfig.UseTokenizerTemplate {
					template = config.GetModelTemplate() // TODO: this should be the parsed jinja template. But for now this is the best we can do.
				} else {
					template = predInput
				}
				thinkingStartToken := thinkingStartTokenFor(config, template)

				xlog.Debug("Thinking start token", "thinkingStartToken", thinkingStartToken, "template", template)

				// When shouldUseFn, the callback just stores the raw text — tool parsing
				// is deferred to after ComputeChoices so we can check chat deltas first
				// and avoid redundant Go-side parsing.
				var cbRawResult, cbReasoning string

				tokenCallback := func(s string, c *[]schema.Choice) {
					reasoning, s := reason.ExtractReasoningComplete(s, thinkingStartToken, config.ReasoningConfig)

					if !shouldUseFn {
						stopReason := FinishReasonStop
						message := &schema.Message{Role: "assistant", Content: &s}
						if reasoning != "" {
							message.Reasoning = &reasoning
						}
						*c = append(*c, schema.Choice{FinishReason: &stopReason, Index: len(*c), Message: message})
						return
					}

					// Store raw text for deferred tool parsing
					cbRawResult = s
					cbReasoning = reasoning
				}

				var result []schema.Choice
				var tokenUsage backend.TokenUsage
				var err error

				var chatDeltas []*pb.ChatDelta
				result, tokenUsage, chatDeltas, err = ComputeChoices(
					input,
					predInput,
					config,
					cl,
					startupOptions,
					ml,
					tokenCallback,
					nil,
					func(attempt int) bool {
						if !shouldUseFn {
							return false
						}
						// Retry when backend produced only reasoning and no content/tool calls.
						// Full tool parsing is deferred until after ComputeChoices returns
						// (when chat deltas are available), but we can detect the empty case here.
						if cbRawResult == "" && textContentToReturn == "" {
							xlog.Warn("Backend produced reasoning without actionable content, retrying",
								"reasoning_len", len(cbReasoning), "attempt", attempt+1)
							cbRawResult = ""
							cbReasoning = ""
							textContentToReturn = ""
							return true
						}
						return false
					},
				)
				if err != nil {
					return backendRequestError(err)
				}

				// For non-tool requests: prefer C++ autoparser chat deltas over
				// Go-side tag extraction (which can mangle output when thinkingStartToken
				// differs from the model's actual reasoning tags, e.g. Gemma 4).
				if !shouldUseFn {
					result = applyAutoparserOverride(chatDeltas, thinkingStartToken, config.ReasoningConfig, result)
				}

				// Tool parsing is deferred here (only when shouldUseFn) so chat deltas are available
				if shouldUseFn {
					resolved := resolveNonStreamToolCalls(chatDeltas, cbRawResult, cbReasoning, config,
						functions.DeclaredFunctions(input.Functions, input.Tools), noActionName, serverSideTool(mcpExecutor),
						functions.DropEnded(tokenUsage.Completion, config.Maxtokens))
					funcResults := resolved.calls
					textContentToReturn = resolved.content
					cbReasoning = resolved.reasoning
					cbRawResult = resolved.raw

					noActionsToRun := len(funcResults) > 0 && funcResults[0].Name == noActionName || len(funcResults) == 0

					switch {
					case noActionsToRun:
						// Use textContentToReturn if available (e.g. from ChatDeltas),
						// otherwise fall back to cbRawResult for legacy Go-side parsing.
						questionInput := cbRawResult
						if textContentToReturn != "" {
							questionInput = textContentToReturn
						}
						qResult, qErr := handleQuestion(config, funcResults, questionInput, predInput)
						if qErr != nil {
							xlog.Error("error handling question", "error", qErr)
						}

						stopReason := FinishReasonStop
						message := &schema.Message{Role: "assistant", Content: &qResult}
						if cbReasoning != "" {
							message.Reasoning = &cbReasoning
						}
						result = append(result, schema.Choice{
							FinishReason: &stopReason,
							Message:      message,
						})
					default:
						toolCallsReason := FinishReasonToolCalls
						toolChoice := schema.Choice{
							FinishReason: &toolCallsReason,
							Message: &schema.Message{
								Role: "assistant",
							},
						}
						if cbReasoning != "" {
							toolChoice.Message.Reasoning = &cbReasoning
						}

						for _, ss := range funcResults {
							name, args := ss.Name, ss.Arguments
							toolCallID := ss.ID
							if toolCallID == "" {
								toolCallID = id
							}
							if len(input.Tools) > 0 {
								toolChoice.Message.Content = textContentToReturn
								toolChoice.Message.ToolCalls = append(toolChoice.Message.ToolCalls,
									schema.ToolCall{
										ID:   toolCallID,
										Type: "function",
										FunctionCall: schema.FunctionCall{
											Name:      name,
											Arguments: args,
										},
									},
								)
							} else {
								// Deprecated function_call format
								functionCallReason := FinishReasonFunctionCall
								message := &schema.Message{
									Role:    "assistant",
									Content: &textContentToReturn,
									FunctionCall: map[string]any{
										"name":      name,
										"arguments": args,
									},
								}
								if cbReasoning != "" {
									message.Reasoning = &cbReasoning
								}
								result = append(result, schema.Choice{
									FinishReason: &functionCallReason,
									Message:      message,
								})
							}
						}

						if len(input.Tools) > 0 {
							result = append(result, toolChoice)
						}
					}
				}

				// Automatic tool parsing fallback: when no tools/functions were in the
				// request but the model emitted tool call markup, parse and surface them.
				if !shouldUseFn && config.FunctionsConfig.AutomaticToolParsingFallback && len(result) > 0 {
					for i, choice := range result {
						if choice.Message == nil || choice.Message.Content == nil {
							continue
						}
						contentStr, ok := choice.Message.Content.(string)
						if !ok || contentStr == "" {
							continue
						}
						parsed := functions.ParseFunctionCall(contentStr, config.FunctionsConfig)
						if len(parsed) == 0 {
							continue
						}
						stripped := functions.StripToolCallMarkup(contentStr)
						toolCallsReason := FinishReasonToolCalls
						result[i].FinishReason = &toolCallsReason
						if stripped != "" {
							result[i].Message.Content = &stripped
						} else {
							result[i].Message.Content = nil
						}
						for _, fc := range parsed {
							toolCallID := fc.ID
							if toolCallID == "" {
								toolCallID = id
							}
							result[i].Message.ToolCalls = append(result[i].Message.ToolCalls,
								schema.ToolCall{
									ID:   toolCallID,
									Type: "function",
									FunctionCall: schema.FunctionCall{
										Name:      fc.Name,
										Arguments: fc.Arguments,
									},
								},
							)
						}
					}
				}

				// MCP server-side tool execution loop:
				// If we have MCP tools and the model returned tool_calls, execute MCP tools
				// and re-run inference with the results appended to the conversation.
				if hasMCPTools && len(result) > 0 {
					var mcpCallsExecuted bool
					for _, choice := range result {
						if choice.Message == nil || len(choice.Message.ToolCalls) == 0 {
							continue
						}
						// Check if any tool calls are MCP tools
						var hasMCPCalls bool
						for _, tc := range choice.Message.ToolCalls {
							if mcpExecutor != nil && mcpExecutor.IsTool(tc.FunctionCall.Name) {
								hasMCPCalls = true
								break
							}
						}
						if !hasMCPCalls {
							continue
						}

						// Append assistant message with tool_calls to conversation
						assistantContent := ""
						if choice.Message.Content != nil {
							if s, ok := choice.Message.Content.(string); ok {
								assistantContent = s
							} else if sp, ok := choice.Message.Content.(*string); ok && sp != nil {
								assistantContent = *sp
							}
						}
						assistantMsg := schema.Message{
							Role:      "assistant",
							Content:   assistantContent,
							ToolCalls: choice.Message.ToolCalls,
						}
						input.Messages = append(input.Messages, assistantMsg)

						// Execute each MCP tool call and append results
						for _, tc := range choice.Message.ToolCalls {
							if mcpExecutor == nil || !mcpExecutor.IsTool(tc.FunctionCall.Name) {
								continue
							}
							xlog.Debug("Executing MCP tool", "tool", tc.FunctionCall.Name, "arguments", privacy.Redact(c.Request().Context(), tc.FunctionCall.Arguments), "iteration", mcpIteration)
							toolResult, toolErr := mcpExecutor.ExecuteTool(c.Request().Context(), tc.FunctionCall.Name, tc.FunctionCall.Arguments)
							if toolErr != nil {
								xlog.Error("MCP tool execution failed", "tool", tc.FunctionCall.Name, "error", toolErr)
								toolResult = fmt.Sprintf("Error: %v", toolErr)
							} else {
								// A failed call delivers no evidence for the answer.
								evidence.markToolExecuted(toolResult)
							}
							input.Messages = append(input.Messages, schema.Message{
								Role:          "tool",
								Content:       toolResult,
								StringContent: toolResult,
								ToolCallID:    tc.ID,
								Name:          tc.FunctionCall.Name,
							})
							mcpCallsExecuted = true
						}
					}

					if mcpCallsExecuted {
						xlog.Debug("MCP tools executed, re-running inference", "iteration", mcpIteration, "messages", len(input.Messages))
						continue // next MCP iteration
					}
				}

				// If generation hit the max_tokens ceiling, report "length"
				// instead of a natural "stop" (issue #9716). Mirrors the
				// streaming path; tool/function finish reasons are untouched.
				// tokenUsage adds up the n completions, so it only describes a
				// single choice when n is 1. With n > 1, ComputeChoices already
				// checked each completion against its own token count, except
				// for tool requests: their choice is built after it returns, so
				// the sum is still the only signal there.
				if (input.N <= 1 || shouldUseFn) && reachedTokenBudget(tokenUsage.Completion, config.Maxtokens) {
					markLengthFinish(result)
				}

				evidence.apply(result)
				attachAudio(input.AudioOutput, id, result, time.Now())

				// No MCP tools to execute (or no MCP tools configured), return response
				usage := streamUsageFromTokenUsage(tokenUsage, extraUsage)
				usage.CompressionMeta = middleware.CompressionMetadata(c)

				resp := &schema.OpenAIResponse{
					ID:      id,
					Created: created,
					Model:   input.Model, // we have to return what the user sent here, due to OpenAI spec.
					Choices: result,
					Object:  "chat.completion",
					Usage:   &usage,
					// The tier that applied, as OpenAI echoes it.
					ServiceTier: priority.Of(input.Context).ServiceTier(),
				}
				respData, _ := json.Marshal(resp)
				xlog.Debug("Response", "response", privacy.Redact(c.Request().Context(), string(respData)))

				middleware.StampUsage(c, input.Model, usage.PromptTokens, usage.CompletionTokens)

				// Return the prediction in the response body
				return c.JSON(200, resp)
			} // end MCP iteration loop

			// Should not reach here, but safety fallback
			return fmt.Errorf("MCP iteration limit reached")
		}
	}
}

func handleQuestion(config *config.ModelConfig, funcResults []functions.FuncCallResults, result, prompt string) (string, error) {
	if len(funcResults) == 0 && result != "" {
		xlog.Debug("nothing function results but we had a message from the LLM")

		return result, nil
	}

	xlog.Debug("nothing to do, computing a reply")
	arg := ""
	if len(funcResults) > 0 {
		arg = funcResults[0].Arguments
	}
	// If there is a message that the LLM already sends as part of the JSON reply, use it
	arguments := map[string]any{}
	if err := json.Unmarshal([]byte(arg), &arguments); err != nil {
		xlog.Debug("handleQuestion: function result did not contain a valid JSON object")
	}
	m, exists := arguments["message"]
	if exists {
		switch message := m.(type) {
		case string:
			if message != "" {
				xlog.Debug("Reply received from LLM", "message", config.FunctionsConfig.LogText(message))
				message = backend.Finetune(*config, prompt, message)
				xlog.Debug("Reply received from LLM(finetuned)", "message", config.FunctionsConfig.LogText(message))

				return message, nil
			}
		}
	}

	xlog.Debug("No action received from LLM, without a message, computing a reply")

	return "", nil
}

// forwardCloudProxyOpenAIViaBackend marshals the OpenAI request and
// hands off to the cloud-proxy gRPC backend which does the outbound
// HTTP. The chat endpoint owns the body construction because it's the
// only place the request lands as a parsed *schema.OpenAIRequest.
// Request-side PII redaction already ran in the middleware; the
// response is forwarded unmodified.
func forwardCloudProxyOpenAIViaBackend(c echo.Context, cfg *config.ModelConfig, input *schema.OpenAIRequest, ml *model.ModelLoader, appConfig *config.ApplicationConfig) error {
	body, err := cloudProxyPassthroughBody(input)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "cloudproxy: marshal request: "+err.Error())
	}
	return cloudproxy.ForwardViaBackend(c, cfg, "", body, ml, appConfig)
}

// cloudProxyPassthroughBody marshals the request for the upstream. The request
// middleware copies tools into functions and tool_choice into function_call for
// the local pipeline; strict upstreams reject those deprecated fields, so only
// what the client sent is forwarded.
func cloudProxyPassthroughBody(input *schema.OpenAIRequest) ([]byte, error) {
	out := *input
	// The mirrored functions are appended after the client's own.
	if n := len(out.Functions) - len(out.Tools); len(out.Tools) > 0 && n >= 0 {
		out.Functions = out.Functions[:n]
	}
	if out.ToolsChoice != nil {
		out.FunctionCall = nil
	}
	return json.Marshal(&out)
}
