// SPDX-License-Identifier: MIT
package hostsettings

import (
	"context"
	"slices"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// ProfileWarmup is called by the owner supervisor, including during recovery
// before the frontend gateway exists. Read the actual settings snapshot at
// each launch; never send the access lists to the add-on. Startup has no chat
// actor, so only profiles allowed without a role or identity are eligible.
func (s *Store) ProfileWarmup(ctx context.Context, m contract.Manifest) *contract.ProfileWarmup {
	defs := m.Capabilities.ToolDefinitions
	if s == nil || !slices.ContainsFunc(defs, func(d contract.ToolDefinition) bool { return contract.IsProfilePreparation(defs, d) }) {
		return nil
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return nil
	}
	if provider := snap.Policy.ToolProviders["bash"]; provider != "" && provider != m.ID {
		return nil
	}
	tool, _ := contract.CommandsTool(defs)
	pol := snap.Policy.SandboxPolicy()
	def := pol.DefaultProfile()
	if _, ok := tool.Execution.ProfileByID(def); !ok || !pol.Allows(def, "", "") {
		def = contract.FallbackProfile
	}
	hint := &contract.ProfileWarmup{}
	for _, p := range tool.Execution.Profiles {
		if pol.Allows(p.ID, "", "") && !pol.Pinned(p.ID) {
			hint.Eligible = append(hint.Eligible, p.ID)
			if p.ID == def {
				hint.Default = def
			}
		}
	}
	return hint
}
