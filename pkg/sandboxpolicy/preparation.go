// SPDX-License-Identifier: MIT
package sandboxpolicy

import (
	"slices"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// ImageResources is the preparation kind requested after an execution profile selection.
const ImageResources = "execution-image"

// PreparationHint applies execution policy before chat identity is available.
// Restricted or pinned images cannot be refreshed on behalf of an unknown user.
func (p Policy) PreparationHint(m contract.Manifest, provider string, resource contract.ResourcePreparation) *contract.PreparationHint {
	if resource.Kind != ImageResources || (provider != "" && provider != m.ID) {
		return nil
	}
	cmd, ok := contract.CommandsTool(m.Capabilities.ToolDefinitions)
	if !ok || cmd.Execution == nil {
		return nil
	}
	def := p.DefaultProfile()
	if _, ok := cmd.Execution.ProfileByID(def); !ok || !p.Allows(def, "", "") {
		def = contract.FallbackProfile
	}
	hint := &contract.PreparationHint{Kind: ImageResources}
	for _, prof := range cmd.Execution.Profiles {
		if slices.Contains(resource.Keys, prof.ID) && p.Allows(prof.ID, "", "") && !p.Pinned(prof.ID) {
			hint.Eligible = append(hint.Eligible, prof.ID)
			if prof.ID == def {
				hint.Default = def
			}
		}
	}
	return hint
}
