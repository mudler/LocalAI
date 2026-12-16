// SPDX-License-Identifier: MIT

package config

import (
	"slices"

	"github.com/mudler/LocalAI/core/schema"
)

// A failover chain has no backend and no templates, so it has nothing to
// infer capabilities from. What it can do is what every one of its targets can
// do, so that a failover switch never lands on a model that cannot serve the
// request. The loader hands out a chain together with copies of its targets
// (chainTargets), and the capability methods of ModelConfig read them.

// chainReservedUsecases are never inherited by a chain: the models that have
// them are loaded by their own name, without failover resolution. A chain that
// declares one in known_usecases still has it.
const chainReservedUsecases = FLAG_SCORE | FLAG_TOKEN_CLASSIFY | FLAG_DECISIONS |
	FLAG_MOTION | FLAG_REALTIME_AUDIO

// withChainTargetsLocked attaches to a chain copies of the targets that can
// serve it, with aliases resolved. It returns any other config unchanged. The
// loader lock must be held.
func (bcl *ModelConfigLoader) withChainTargetsLocked(c ModelConfig) ModelConfig {
	if !c.IsFailover() {
		return c
	}
	// Not nil even when empty: nil means "no targets attached".
	targets := []ModelConfig{}
	for _, t := range c.Failover.Targets {
		target, ok := bcl.configs[t.Model]
		if ok && target.IsAlias() {
			alias := target
			if target, ok = bcl.configs[alias.Alias]; ok {
				target.applyProfileOverlay(&alias)
			}
		}
		// The request path skips these, so they never serve.
		if !ok || target.IsDisabled() || target.IsAlias() || target.IsFailover() {
			continue
		}
		target.chainTargets = nil
		targets = append(targets, target)
	}
	c.chainTargets = targets
	return c
}

// ChainTargets returns the targets that can serve a chain, or nil for a config
// that is not a chain.
func (c *ModelConfig) ChainTargets() []ModelConfig { return c.chainTargets }

func (c *ModelConfig) isResolvedChain() bool { return c.chainTargets != nil }

// everyTarget reports whether the chain has a target that can serve it and f
// is true for all of them.
func (c *ModelConfig) everyTarget(f func(*ModelConfig) bool) bool {
	for i := range c.chainTargets {
		if !f(&c.chainTargets[i]) {
			return false
		}
	}
	return len(c.chainTargets) > 0
}

// anyTarget reports whether f is true for the config itself or, for a chain,
// for one of its targets.
func (c *ModelConfig) anyTarget(f func(*ModelConfig) bool) bool {
	if f(c) {
		return true
	}
	for i := range c.chainTargets {
		if f(&c.chainTargets[i]) {
			return true
		}
	}
	return false
}

func (c *ModelConfig) chainHasUsecases(u ModelConfigUsecase) bool {
	// A declared list wins over what the targets have.
	if c.KnownUsecases != nil && *c.KnownUsecases != FLAG_ANY {
		if u&FLAG_VISION != 0 && c.VisionSupported() {
			u &^= FLAG_VISION
		}
		return u&*c.KnownUsecases == u
	}
	if u&chainReservedUsecases != 0 {
		return false
	}
	return c.everyTarget(func(t *ModelConfig) bool { return t.HasUsecases(u) })
}

// UsecaseStrings is the known_usecases list that listings report. For a chain
// it includes what the targets give it, which KnownUsecaseStrings (the
// serialized field) must not.
func (c *ModelConfig) UsecaseStrings() []string {
	if !c.isResolvedChain() {
		return c.KnownUsecaseStrings
	}
	out := []string{}
	for name, u := range GetAllModelConfigUsecases() {
		if c.HasUsecases(u) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// ServesRemotely reports whether a request to the model can leave this server
// through a proxy backend: the model itself or one of a chain's targets.
func (c *ModelConfig) ServesRemotely() bool {
	return c.anyTarget(func(t *ModelConfig) bool { return t.IsRemoteProxy() })
}

// EffectiveMCP is the MCP configuration a chat with the model offers. A chain
// without MCP servers of its own offers them only when every target has the
// same ones, so they do not change when the chain switches.
func (c *ModelConfig) EffectiveMCP() MCPConfig {
	if c.MCP.HasMCPServers() || len(c.chainTargets) == 0 {
		return c.MCP
	}
	out := c.chainTargets[0].MCP
	for _, t := range c.chainTargets[1:] {
		if t.MCP.Servers != out.Servers || t.MCP.Stdio != out.Stdio {
			return c.MCP
		}
		out.Auto = out.Auto && t.MCP.Auto
	}
	return out
}

// ChainContextSize is the smallest context_size of a chain's targets, or 0
// when the config is not a chain or a target has none.
func (c *ModelConfig) ChainContextSize() int {
	smallest := 0
	for _, t := range c.chainTargets {
		if t.ContextSize == nil || *t.ContextSize <= 0 {
			return 0
		}
		if smallest == 0 || *t.ContextSize < smallest {
			smallest = *t.ContextSize
		}
	}
	return smallest
}

// chainModalities is the intersection of the targets' modalities, plus what
// the chain declares itself.
func (c *ModelConfig) chainModalities(declared []string, of func(*ModelConfig) []string) []string {
	modalities := declaredModalities(declared)
	for _, m := range modalityOrder {
		if c.everyTarget(func(t *ModelConfig) bool { return slices.Contains(of(t), m) }) {
			modalities[m] = true
		}
	}
	return orderedModalities(modalities)
}

// chainThreeDOperations returns the operations that every target offers, with
// the parameters of the first.
func (c *ModelConfig) chainThreeDOperations() []schema.ThreeDOperation {
	if len(c.chainTargets) == 0 {
		return nil
	}
	var out []schema.ThreeDOperation
	for _, op := range c.chainTargets[0].ThreeDOperations() {
		if c.everyTarget(func(t *ModelConfig) bool {
			return slices.ContainsFunc(t.ThreeDOperations(), func(o schema.ThreeDOperation) bool { return o.ID == op.ID })
		}) {
			out = append(out, op)
		}
	}
	return out
}

// chainTTSVoices returns the voices that every target has, so a voice that
// works keeps working after a switch.
func (c *ModelConfig) chainTTSVoices() []TTSVoice {
	if len(c.chainTargets) == 0 {
		return nil
	}
	var out []TTSVoice
	for _, voice := range TTSVoicesForModel(&c.chainTargets[0]) {
		if c.everyTarget(func(t *ModelConfig) bool {
			return slices.ContainsFunc(TTSVoicesForModel(t), func(v TTSVoice) bool { return v.Name == voice.Name })
		}) {
			out = append(out, voice)
		}
	}
	return out
}

// ResidentIn reports whether a request to the model finds it loaded. For a
// chain that is its first target, or any target when the chain spreads its
// requests over them.
func (c *ModelConfig) ResidentIn(loaded map[string]bool) bool {
	if loaded[c.Name] {
		return true
	}
	for i, t := range c.chainTargets {
		if (i == 0 || c.Failover.Balanced()) && loaded[t.Name] {
			return true
		}
	}
	return false
}
