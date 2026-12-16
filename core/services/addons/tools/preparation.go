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
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// PrepareResource uses the owner action channel, not a possibly cached status
// read. The calling host feature must authorize the choice before requesting
// work. The adapter checks the live provider declaration and binds the actor.
func (t *ToolAdapter) PrepareResource(ctx context.Context, actor contract.Actor, call ChatCall, addon, kind, key string) error {
	b := hostops.Binding{Principal: call.principal, ChatID: call.conversation}
	if !t.actions || !b.Valid() || !ValidConversationID(call.conversation) || !contract.ValidName(kind) || !contract.ValidName(key) {
		return ErrInvalidArguments
	}
	list, err := t.visible(ctx, actor)
	if err != nil {
		return err
	}
	for _, app := range list {
		if app.ID != addon {
			continue
		}
		def, ok := contract.PreparationFor(app.ToolDefinitions, kind)
		if !ok || !slices.Contains(app.Tools, def.Name) || app.JobsTool == def.Name {
			return ErrUnknownTool
		}
		// A custom profile is not a key the manifest can list. The host that
		// authorized the choice vouches for it with its definition.
		c, _ := contract.ExecutionCallFrom(ctx)
		custom := kind == sandboxpolicy.ImageResources && c.Custom != nil && c.Custom.Selected != nil && c.Custom.Selected.ID == key
		if !custom && !slices.Contains(def.Preparation.Keys, key) {
			return ErrInvalidArguments
		}
		raw, _ := json.Marshal(map[string]string{"key": key})
		_, body, err := toolargs.BindDefinition(def, raw)
		if err != nil {
			return err
		}
		// After the check of the arguments, as for a commands call.
		body = withExecutionCall(ctx, body)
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
	return ErrUnknownTool
}
