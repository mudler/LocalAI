// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"slices"
)

// ResourcePreparation binds a host-only action to one class of provider
// resources. Keys are opaque provider-local identifiers, never URLs or paths.
// A declaration advertises support; it does not authorize a selection.
type ResourcePreparation struct {
	Kind string   `json:"kind"`
	Keys []string `json:"keys"`
}

// PreparationHint is the owner's optional launch decision for one resource
// kind. A provider may warm Default and refresh previously used Eligible keys.
// Omission means do nothing; policy rules and user lists never cross the wire.
type PreparationHint struct {
	Kind     string   `json:"kind"`
	Default  string   `json:"default,omitempty"`
	Eligible []string `json:"eligible"`
}

// ValidPreparation checks the dispatch boundary as well as install-time shape.
func ValidPreparation(d ToolDefinition) bool {
	p := d.Preparation
	if p == nil || !ValidName(p.Kind) || len(p.Keys) == 0 || len(p.Keys) > 32 || !uniqueIDs(p.Keys) || !d.UIOnly || d.Kind != ToolKindAction || d.Shadows != "" {
		return false
	}
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	return ValidateDefinitionSchema(d) == nil && json.Unmarshal(d.InputSchema, &schema) == nil && len(schema.Properties) == 1 && schema.Properties["key"].Type == "string" && slices.Equal(schema.Required, []string{"key"})
}

func PreparationFor(defs []ToolDefinition, kind string) (ToolDefinition, bool) {
	for _, d := range defs {
		if d.Preparation != nil && d.Preparation.Kind == kind && ValidPreparation(d) {
			return d, true
		}
	}
	return ToolDefinition{}, false
}

// AllowsHint prevents a startup resolver from sending undeclared resource keys.
func (p ResourcePreparation) AllowsHint(h *PreparationHint) bool {
	if h == nil || h.Kind != p.Kind || len(h.Eligible) > len(p.Keys) || !uniqueIDs(h.Eligible) || (h.Default != "" && !slices.Contains(h.Eligible, h.Default)) {
		return false
	}
	for _, key := range h.Eligible {
		if !slices.Contains(p.Keys, key) {
			return false
		}
	}
	return true
}
