// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/toolargs"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// PrepareProfile uses the owner action channel, not a possibly cached status
// read. Only the chat service calls it, after accepting a selection.
func (t *ToolAdapter) PrepareProfile(ctx context.Context, actor contract.Actor, call ChatCall, addon, profile string) error {
	b := hostops.Binding{Principal: call.principal, ChatID: call.conversation}
	if !t.actions || !b.Valid() || !ValidConversationID(call.conversation) || !contract.ValidProfileID(profile) {
		return ErrInvalidArguments
	}
	list, err := t.visible(ctx, actor)
	if err != nil {
		return err
	}
	for _, app := range list {
		if app.ID != addon || !slices.Contains(app.Tools, contract.PrepareProfileTool) {
			continue
		}
		cmd, ok := contract.CommandsTool(app.ToolDefinitions)
		if !ok {
			return ErrUnknownTool
		}
		if _, known := cmd.Execution.ProfileByID(profile); !known {
			return ErrInvalidArguments
		}
		for _, def := range app.ToolDefinitions {
			if !contract.IsProfilePreparation(app.ToolDefinitions, def) || app.JobsTool == def.Name {
				continue
			}
			raw, _ := json.Marshal(map[string]string{"profile": profile})
			_, body, err := toolargs.BindDefinition(def, raw)
			if err != nil {
				return err
			}
			ab, ok := t.backend.(ActBackend)
			if !ok {
				return gateway.ErrUnavailable
			}
			op, err := t.newID()
			if err != nil {
				return gateway.ErrUnavailable
			}
			_, err = ab.Act(hostops.WithBinding(ctx, b), actor, contract.Request{AddonID: app.ID, ResourceID: toolargs.ActionResourceID(call.conversation), OperationID: op, Generation: app.Generation, Action: "act", Arguments: body})
			return err
		}
	}
	return ErrUnknownTool
}
