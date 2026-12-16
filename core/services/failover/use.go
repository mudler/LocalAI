package failover

// The HTTP request pipeline resolves a failover chain for itself. Every other
// place that takes a model name and runs it (router classifiers, websockets,
// detectors, the compressor, ...) does it here, so a chain works wherever an
// alias works.

import (
	"context"
	"fmt"

	"github.com/mudler/LocalAI/core/config"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// LoadTarget returns a copy of the config that serves target for chain: alias
// resolved, the chain's MCP servers applied and, for a remote target, the
// upstream model name set.
func LoadTarget(cl *config.ModelConfigLoader, app *config.ApplicationConfig, chain, target string) (*config.ModelConfig, error) {
	cfg, err := cl.LoadModelConfigFileByNameDefaultOptions(target, app)
	if err != nil {
		return nil, err
	}
	resolved, _, err := cl.ResolveAlias(cfg)
	if err != nil {
		return nil, err
	}
	if chainCfg, ok := cl.GetModelConfig(chain); ok {
		resolved.ApplyChainMCP(&chainCfg)
	}
	PrepareTarget(resolved)
	return resolved, nil
}

// usable rejects a target that cannot serve at all. The error is a capability
// gap: the next target is tried and this one is not counted as failed.
func usable(chain string, cfg *config.ModelConfig) error {
	if cfg.IsDisabled() || cfg.IsFailover() {
		return grpcstatus.Errorf(codes.Unimplemented, "failover chain %q: target %q is disabled or is itself a chain", chain, cfg.Name)
	}
	return nil
}

func chainOf(m *Manager, cl *config.ModelConfigLoader, cfg *config.ModelConfig) (*config.ModelConfig, error) {
	if cfg == nil || !cfg.IsAlias() && !cfg.IsFailover() {
		return cfg, nil
	}
	resolved, _, err := cl.ResolveAlias(cfg)
	if err != nil {
		return nil, err
	}
	if resolved.IsFailover() && m == nil {
		return nil, fmt.Errorf("model %q is a failover chain, but failover is not running", resolved.Name)
	}
	return resolved, nil
}

// Run calls fn with the config that serves cfg now. A plain model is passed as
// it is and an alias as its target. A chain goes through its failover plan: fn
// runs on a healthy target and runs again on the next one when it fails before
// it calls commit.
func Run(ctx context.Context, m *Manager, cl *config.ModelConfigLoader, app *config.ApplicationConfig, cfg *config.ModelConfig, fn func(ctx context.Context, cfg *config.ModelConfig, commit func()) error) error {
	cfg, err := chainOf(m, cl, cfg)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.IsFailover() {
		return fn(ctx, cfg, func() {})
	}
	chain := cfg.Name
	return m.Do(ctx, chain, func(ctx context.Context, target string, commit func()) error {
		t, err := LoadTarget(cl, app, chain, target)
		if err != nil {
			return err
		}
		if err := usable(chain, t); err != nil {
			return err
		}
		if err := fn(ctx, t, commit); err != nil {
			RecordAttemptTrace(app.EnableTracing, chain, target, err)
			return err
		}
		return nil
	})
}

// Select is Run for a use that outlives one call, such as a session: it returns
// the config to keep, the target a new request would get now. It reports
// nothing about that target's health.
func Select(m *Manager, cl *config.ModelConfigLoader, app *config.ApplicationConfig, cfg *config.ModelConfig) (*config.ModelConfig, error) {
	cfg, err := chainOf(m, cl, cfg)
	if err != nil || cfg == nil || !cfg.IsFailover() {
		return cfg, err
	}
	att, err := m.Plan(cfg.Name)
	if err != nil {
		return nil, err
	}
	defer att.Release()
	for {
		t, err := LoadTarget(cl, app, cfg.Name, att.Target())
		if err == nil {
			err = usable(cfg.Name, t)
		}
		if err == nil {
			return t, nil
		}
		if !att.Skip() {
			return nil, err
		}
	}
}
