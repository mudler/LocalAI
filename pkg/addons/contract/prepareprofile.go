// SPDX-License-Identifier: MIT
package contract

// PrepareProfileTool is the optional host-only action that warms an execution
// profile's image. Neither the status tool nor a command triggers this action.
const PrepareProfileTool = "prepare-profile"

// IsProfilePreparation reports a provider's opt-in to selection preparation.
// A tool of the same name on an unrelated add-on is not this capability.
func IsProfilePreparation(defs []ToolDefinition, d ToolDefinition) bool {
	if d.Name != PrepareProfileTool || !d.UIOnly || d.Kind != ToolKindAction || d.Shadows != "" {
		return false
	}
	cmd, ok := CommandsTool(defs)
	return ok && cmd.Execution != nil && len(cmd.Execution.Profiles) > 0
}

// ProfileWarmup is a cache hint from the owner, not command authority. Eligible
// names may be refreshed after an upgrade only if this machine used them.
// A missing hint schedules no work. No user lists or policy rules travel to
// the add-on.
type ProfileWarmup struct {
	Default  string   `json:"default,omitempty"`
	Eligible []string `json:"eligible"`
}
