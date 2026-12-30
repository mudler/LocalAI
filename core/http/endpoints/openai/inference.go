package openai

import (
	"encoding/json"
	"strings"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"

	"github.com/mudler/LocalAI/core/schema"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	model "github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// reachedTokenBudget reports whether generation stopped because it reached the
// configured max_tokens ceiling. A maxTokens of nil or <= 0 means "no limit".
// Used to suppress regeneration retries (which would just hit the same ceiling
// again) and to report finish_reason "length" instead of "stop" (issue #9716).
func reachedTokenBudget(completion int, maxTokens *int) bool {
	return maxTokens != nil && *maxTokens > 0 && completion >= *maxTokens
}

// markLengthFinish turns the "stop" finish reason of choices into "length".
// Tool and function finish reasons are left alone.
func markLengthFinish(choices []schema.Choice) {
	for i := range choices {
		if choices[i].FinishReason != nil && *choices[i].FinishReason == FinishReasonStop {
			lengthReason := FinishReasonLength
			choices[i].FinishReason = &lengthReason
		}
	}
}

func ComputeChoices(
	req *schema.OpenAIRequest,
	predInput string,
	config *config.ModelConfig,
	bcl *config.ModelConfigLoader,
	o *config.ApplicationConfig,
	loader *model.ModelLoader,
	cb func(string, *[]schema.Choice),
	tokenCallback func(string, backend.TokenUsage) bool,
	shouldRetry ...func(int) bool,
) ([]schema.Choice, backend.TokenUsage, []*pb.ChatDelta, error) {
	n := req.N // number of completions to return
	result := []schema.Choice{}

	if n == 0 {
		n = 1
	}

	// Extract the optional shouldRetry callback
	var shouldRetryFn func(int) bool
	if len(shouldRetry) > 0 {
		shouldRetryFn = shouldRetry[0]
	}

	images := []string{}
	for _, m := range req.Messages {
		images = append(images, m.StringImages...)
	}
	videos := []string{}
	for _, m := range req.Messages {
		videos = append(videos, m.StringVideos...)
	}
	audios := []string{}
	for _, m := range req.Messages {
		audios = append(audios, m.StringAudios...)
	}

	// Serialize tools and tool_choice to JSON strings
	toolsJSON := ""
	if len(req.Tools) > 0 {
		toolsBytes, err := json.Marshal(req.Tools)
		if err == nil {
			toolsJSON = string(toolsBytes)
		}
	}
	toolChoiceJSON := ""
	if req.ToolsChoice != nil {
		toolChoiceBytes, err := json.Marshal(req.ToolsChoice)
		if err == nil {
			toolChoiceJSON = string(toolChoiceBytes)
		}
	}

	// Extract logprobs from request
	// According to OpenAI API: logprobs is boolean, top_logprobs (0-20) controls how many top tokens per position
	var logprobs *int
	var topLogprobs *int
	if req.Logprobs.IsEnabled() {
		// top_logprobs defaults to 0: the logprob of each sampled token, no alternatives.
		top := 0
		if req.TopLogprobs != nil {
			top = *req.TopLogprobs
		}
		topLogprobs = &top
		// The backends read Logprobs as the number of candidates to score per
		// position and treat 0 as "off", so ask for at least one: the sampled
		// token's logprob is returned either way, and a top_logprobs of 0
		// would otherwise switch logprobs off altogether.
		count := max(top, 1)
		logprobs = &count
	}

	// Extract logit_bias from request
	// According to OpenAI API: logit_bias is a map of token IDs (as strings) to bias values (-100 to 100)
	var logitBias map[string]float64
	if len(req.LogitBias) > 0 {
		logitBias = req.LogitBias
	}

	// Native chat templates must receive roles and messages, not a flattened
	// prompt: Python backends treat a nonempty prompt as a completion request.
	backendInput := predInput
	if config.TemplateConfig.UseTokenizerTemplate && len(req.Messages) > 0 {
		backendInput = ""
	}

	// get the model function to call for the result
	predFunc, err := backend.ModelInferenceFunc(
		req.Context, backendInput, req.Messages, images, videos, audios, loader, config, bcl, o, tokenCallback, toolsJSON, toolChoiceJSON, logprobs, topLogprobs, logitBias, req.Metadata)
	if err != nil {
		return result, backend.TokenUsage{}, nil, err
	}

	tokenUsage := backend.TokenUsage{}
	var allChatDeltas []*pb.ChatDelta

	const maxRetries = 5

	for completion := range n {
		var prediction backend.LLMResponse
		// Choices of the earlier completions of this request. A retry of
		// this completion drops only what this completion appended.
		choicesBefore := len(result)
		var attemptUsage backend.TokenUsage

		for attempt := 0; attempt <= maxRetries; attempt++ {
			p, err := predFunc()
			if err != nil {
				return result, backend.TokenUsage{}, nil, err
			}
			prediction = p
			if req.AudioOutput != nil {
				req.AudioOutput.Set(completion, p.Audio, p.AudioSampleRate)
			}

			// budgetExhausted is true when the model stopped because it reached
			// the configured max_tokens ceiling. None of the retry paths below
			// should fire in that case: regenerating would just hit the same
			// ceiling again and multiply token consumption (issue #9716). A
			// thinking model that spends its whole budget on the reasoning block
			// produces an empty content / reasoning-only response, which would
			// otherwise look like a failed generation worth retrying. This is a
			// "length" finish, not an empty one.
			budgetExhausted := reachedTokenBudget(prediction.Usage.Completion, config.Maxtokens)

			// Built-in: retry on truly empty response (no tokens at all).
			// However, when the C++ autoparser is active, it clears the raw
			// message and delivers content via ChatDeltas instead. Do NOT
			// retry if ChatDeltas contain tool calls or content.
			if strings.TrimSpace(prediction.Response) == "" && attempt < maxRetries && !budgetExhausted {
				hasChatDeltaData := false
				for _, d := range prediction.ChatDeltas {
					if d.Content != "" || len(d.ToolCalls) > 0 {
						hasChatDeltaData = true
						break
					}
				}
				if !hasChatDeltaData {
					xlog.Warn("Backend returned empty response, retrying",
						"attempt", attempt+1, "maxRetries", maxRetries)
					continue
				}
			}

			// A retried attempt replaces the usage of the one before it; the
			// completions of n add up below.
			attemptUsage = prediction.Usage

			allChatDeltas = prediction.ChatDeltas

			finetunedResponse := backend.Finetune(*config, predInput, prediction.Response)
			cb(finetunedResponse, &result)
			// allChatDeltas only keeps the last completion; the choices of
			// this one carry their own deltas so n > 1 can use each of them.
			if len(prediction.ChatDeltas) > 0 {
				for i := choicesBefore; i < len(result); i++ {
					result[i].ChatDeltas = prediction.ChatDeltas
				}
			}

			// Caller-driven retry (tool parsing, reasoning-only, etc.).
			// When the C++ autoparser is active, it may deliver parsed data
			// via ChatDeltas while also keeping the raw response. If ChatDeltas
			// contain actionable data (content or tool calls), skip the caller
			// retry — the autoparser already parsed the response successfully.
			// Note: we check ChatDeltas regardless of whether Response is empty,
			// because thinking models (e.g. Gemma 4) produce a non-empty Response
			// that the Go-side reasoning extraction can misclassify as reasoning-only.
			skipCallerRetry := false
			if len(prediction.ChatDeltas) > 0 {
				for _, d := range prediction.ChatDeltas {
					if d.Content != "" || len(d.ToolCalls) > 0 {
						skipCallerRetry = true
						break
					}
				}
			}
			if shouldRetryFn != nil && !skipCallerRetry && !budgetExhausted && shouldRetryFn(attempt) && attempt < maxRetries {
				// Caller has already reset its state inside shouldRetry
				result = result[:choicesBefore]
				allChatDeltas = nil
				continue
			}
			break
		}

		// The prompt is the same for every completion and counts once, as in
		// the OpenAI usage; the generated tokens of the n completions add up.
		tokenUsage.Prompt = attemptUsage.Prompt
		tokenUsage.CachedTokens = attemptUsage.CachedTokens
		tokenUsage.Completion += attemptUsage.Completion
		tokenUsage.TimingPromptProcessing += attemptUsage.TimingPromptProcessing
		tokenUsage.TimingTokenGeneration += attemptUsage.TimingTokenGeneration

		// Whether a completion stopped at max_tokens depends on its own token
		// count: the sum over n completions says nothing about any one of them.
		if reachedTokenBudget(attemptUsage.Completion, config.Maxtokens) {
			markLengthFinish(result[choicesBefore:])
		}

		// Add logprobs to the last choice if present
		if prediction.Logprobs != nil && len(result) > 0 {
			result[len(result)-1].Logprobs = prediction.Logprobs
		}
	}
	return result, tokenUsage, allChatDeltas, err
}
