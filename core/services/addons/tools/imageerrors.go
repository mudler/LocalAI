// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// statusTool is the read of a commands provider that reports its images.
const statusTool = "status"

// ReadImageErrors reads the status of a commands provider that takes custom
// profiles, with the errors of their images. Those can name a registry, so the
// provider gives them only for an argument that no schema declares: every call
// with the arguments of a model is checked against the schema and cannot send
// it. For the same reason this read skips that check, and so it takes no
// arguments. The caller must have checked that the actor is an administrator;
// the provider checks it again.
func (t *ToolAdapter) ReadImageErrors(ctx context.Context, actor contract.Actor, addon string) (ToolResult, error) {
	if !t.actions {
		return ToolResult{}, ErrUnknownTool
	}
	list, err := t.visible(ctx, actor)
	if err != nil {
		return ToolResult{}, err
	}
	for _, app := range list {
		if app.ID != addon {
			continue
		}
		cmd, ok := contract.CommandsTool(app.ToolDefinitions)
		declared := slices.ContainsFunc(app.ToolDefinitions, func(d contract.ToolDefinition) bool {
			return d.Name == statusTool && d.Kind == contract.ToolKindRead
		})
		if !ok || cmd.Execution == nil || !cmd.Execution.CustomProfiles || !declared || !slices.Contains(app.Tools, statusTool) {
			return ToolResult{}, ErrUnknownTool
		}
		args, err := json.Marshal(map[string]any{gateway.ToolKey: statusTool, sandboxpolicy.ImageErrorsArg: true})
		if err != nil {
			return ToolResult{}, err
		}
		op, err := t.newID()
		if err != nil {
			return ToolResult{}, gateway.ErrUnavailable
		}
		out, err := t.backend.Dispatch(ctx, actor, contract.Request{AddonID: app.ID, OperationID: op, Generation: app.Generation, Action: "read", Arguments: args})
		if err != nil {
			return ToolResult{}, err
		}
		return readResult(ToolName(app.ID, statusTool), out)
	}
	return ToolResult{}, ErrUnknownTool
}
