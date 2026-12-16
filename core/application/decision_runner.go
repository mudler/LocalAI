// SPDX-License-Identifier: MIT
package application

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/systemone"
)

// DecisionRunner lazily resolves the named model on every native decision call.
// Construction does not load weights or guess an unavailable model's usecase.
func (a *Application) DecisionRunner(modelName string) backend.DecisionRunner {
	return a.decisionRunner(modelName, a.adapterConfig)
}

func (a *Application) decisionRunner(modelName string, lookup func(string) *config.ModelConfig) backend.DecisionRunner {
	return &failoverDecisionRunner{app: a, modelName: modelName, lookup: lookup}
}

// failoverDecisionRunner runs a decision on a failover chain through its plan,
// and on any other model as backend.NewDecisionRunner does.
type failoverDecisionRunner struct {
	app       *Application
	modelName string
	lookup    func(string) *config.ModelConfig
}

func (r *failoverDecisionRunner) Decide(ctx context.Context, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error) {
	a := r.app
	cfg := r.lookup(r.modelName)
	if cfg != nil {
		if resolved, _, err := a.backendLoader.ResolveAlias(cfg); err == nil && resolved.IsFailover() {
			cfg = resolved
		}
	}
	if cfg == nil || !cfg.IsFailover() || req == nil {
		return backend.NewDecisionRunner(r.modelName, r.lookup, a.modelLoader, a.applicationConfig).Decide(ctx, req)
	}
	// A request that no target can take must not count against one.
	checked := *req
	if checked.Model == "" {
		checked.Model = r.modelName
	}
	if err := systemone.ValidateRequest(&checked); err != nil {
		return nil, err
	}
	var out *schema.SystemOneResponse
	err := failover.Run(ctx, a.failoverManager, a.backendLoader, a.applicationConfig, cfg,
		func(ctx context.Context, target *config.ModelConfig, _ func()) (err error) {
			bound := func(string) *config.ModelConfig { return target }
			out, err = backend.NewDecisionRunner(r.modelName, bound, a.modelLoader, a.applicationConfig).Decide(ctx, req)
			return err
		})
	return out, err
}
