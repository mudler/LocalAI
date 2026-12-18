package compression

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/model"
)

const summarizerInstruction = `Summarize the following conversation for an AI agent to continue coherently. Preserve names, numbers, decisions, URLs, error messages, tool names, and tool results. Drop pleasantries and repetition.`

type InferenceSummarizer struct {
	configs *config.ModelConfigLoader
	models  *model.ModelLoader
	app     *config.ApplicationConfig
	chains  *failover.Manager
}

func NewInferenceSummarizer(configs *config.ModelConfigLoader, models *model.ModelLoader, app *config.ApplicationConfig, chains *failover.Manager) *InferenceSummarizer {
	return &InferenceSummarizer{configs: configs, models: models, app: app, chains: chains}
}

func (s *InferenceSummarizer) Summarize(ctx context.Context, modelName string, messages []schema.Message, maxTokens int) (string, int, error) {
	cfg, err := s.configs.LoadModelConfigFileByNameDefaultOptions(modelName, s.app)
	if err != nil {
		return "", 0, fmt.Errorf("load compressor model %q: %w", modelName, err)
	}
	if cfg == nil {
		return "", 0, fmt.Errorf("load compressor model %q: configuration not found", modelName)
	}
	payload, err := json.Marshal(messages)
	if err != nil {
		return "", 0, fmt.Errorf("encode conversation: %w", err)
	}
	prompt := fmt.Sprintf("%s\n\nMaximum summary length: %d tokens.\n\nConversation:\n%s", summarizerInstruction, maxTokens, payload)
	var response backend.LLMResponse
	err = failover.Run(ctx, s.chains, s.configs, s.app, cfg, func(ctx context.Context, served *config.ModelConfig, _ func()) error {
		runtimeCfg := *served
		runtimeCfg.Maxtokens = &maxTokens
		temperature := 0.0
		runtimeCfg.Temperature = &temperature
		fn, err := backend.ModelInference(ctx, prompt, nil, nil, nil, nil, s.models, &runtimeCfg, s.configs, s.app, nil, "", "", nil, nil, nil, nil)
		if err != nil {
			return err
		}
		response, err = fn()
		return err
	})
	if err != nil {
		return "", 0, err
	}
	summary := strings.TrimSpace(functions.ContentFromChatDeltas(response.ChatDeltas))
	if summary == "" {
		summary = strings.TrimSpace(response.Response)
	}
	if summary == "" {
		return "", 0, fmt.Errorf("compressor model %q returned an empty summary", modelName)
	}
	return summary, response.Usage.Completion, nil
}
