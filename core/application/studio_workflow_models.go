// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/functions/grammars"
)

// decideForWorkflow is the Decision step's model call: the native
// DecisionRunner, bound to the named model on each call. The lookup resolves
// one alias hop, so an automation that references an alias gets the alias
// target's full config instead of the alias stub's empty Backend.
func (a *Application) decideForWorkflow(ctx context.Context, model string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error) {
	return a.decisionRunner(model, a.resolvedAdapterConfig).Decide(ctx, req)
}

// extractForWorkflow is the JSON Extractor step's model call: one request
// whose generation is constrained to the JSON schema (a grammar) when the
// step forces it. The model is resolved on each call, so an edit or a removal
// takes effect at once. Resolution follows a single alias hop, so a step that
// references an alias gets the alias target's full config.
func (a *Application) extractForWorkflow(ctx context.Context, r node.ExtractRequest) (string, error) {
	cfg := a.resolvedAdapterConfig(r.Model)
	if cfg == nil {
		return "", fmt.Errorf("%w: the model %q is not available", node.ErrUnavailable, r.Model)
	}
	runtime := *cfg
	temperature := 0.0
	runtime.Temperature = &temperature
	if runtime.Maxtokens == nil || *runtime.Maxtokens <= 0 || *runtime.Maxtokens > 4096 {
		maxTokens := 4096
		runtime.Maxtokens = &maxTokens
	}
	if r.Force {
		grammar, err := grammars.NewJSONSchemaConverter("").GrammarFromBytes(r.Schema)
		if err != nil {
			return "", fmt.Errorf("extractor: the schema cannot constrain the model: %w", err)
		}
		runtime.Grammar = grammar
	}
	prompt := r.System + "\n\n" + r.Text
	var resp backend.LLMResponse
	err := failover.Run(ctx, a.failoverManager, a.backendLoader, a.applicationConfig, &runtime,
		func(ctx context.Context, served *config.ModelConfig, _ func()) error {
			// A chain serves a target's config: it takes the step's settings.
			step := *served
			step.Temperature, step.Grammar = runtime.Temperature, runtime.Grammar
			if step.Maxtokens == nil || *step.Maxtokens <= 0 || *step.Maxtokens > 4096 {
				step.Maxtokens = runtime.Maxtokens
			}
			fn, err := backend.ModelInference(ctx, prompt, nil, nil, nil, nil, a.modelLoader, &step, a.backendLoader, a.applicationConfig, nil, "", "", nil, nil, nil, nil)
			if err != nil {
				return err
			}
			resp, err = fn()
			return err
		})
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(functions.ContentFromChatDeltas(resp.ChatDeltas))
	if out == "" {
		out = strings.TrimSpace(resp.Response)
	}
	if out == "" {
		return "", fmt.Errorf("extractor: the model %q returned nothing", r.Model)
	}
	return out, nil
}
