// SPDX-License-Identifier: MIT
package hostsettings

import (
	"context"
	"slices"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// PreparationDefault opts a single provider, kind and key into preparation.
// Settings writes replace the bounded list under the owner's revision check.
type PreparationDefault struct {
	Addon string `json:"addon"`
	Kind  string `json:"kind"`
	Key   string `json:"key"`
}

func validatePreparationDefaults(entries []PreparationDefault) error {
	if len(entries) > 32 {
		return ErrInvalid
	}
	seen := map[[2]string]bool{}
	for _, e := range entries {
		id := [2]string{e.Addon, e.Kind}
		if !contract.ValidAddonID(e.Addon) || !contract.ValidName(e.Kind) || !contract.ValidName(e.Key) || e.Kind == sandboxpolicy.ImageResources || seen[id] {
			return ErrInvalid
		}
		seen[id] = true
	}
	return nil
}

// AllowsPreparation is the exact owner opt-in for non-execution resources.
func (p Policy) AllowsPreparation(addon, kind, key string) bool {
	return kind != sandboxpolicy.ImageResources && slices.Contains(p.PreparationDefaults, PreparationDefault{Addon: addon, Kind: kind, Key: key})
}

// PreparationHint routes known resource kinds to the owning feature policy.
// An unrecognized kind has no default authority to download on launch.
func (s *Store) PreparationHint(ctx context.Context, m contract.Manifest, resource contract.ResourcePreparation) *contract.PreparationHint {
	if s == nil {
		return nil
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return nil
	}
	if resource.Kind == sandboxpolicy.ImageResources {
		return snap.Policy.SandboxPolicy().PreparationHint(m, snap.Policy.ToolProviders["bash"], resource)
	}
	for _, key := range resource.Keys {
		if snap.Policy.AllowsPreparation(m.ID, resource.Kind, key) {
			return &contract.PreparationHint{Kind: resource.Kind, Default: key, Eligible: []string{key}}
		}
	}
	return nil
}
