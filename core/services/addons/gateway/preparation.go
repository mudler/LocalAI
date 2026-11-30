// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const ActionPrepareResource = "host-prepare-resource"

// prepareSelectedResource is the administrator's one-shot trigger. Never
// forward caller-supplied action arguments or attach a chat/workspace binding.
// Resolve the tool on the owner against the same generation that will run it.
func (g *Gateway) prepareSelectedResource(ctx context.Context, a contract.Actor, r contract.Request) (contract.Result, error) {
	if g.HostSettingsAdmin == nil {
		return contract.Result{}, ErrForbidden
	}
	if err := ClassifyCheck(g.HostSettingsAdmin(ctx, a)); err != nil {
		return contract.Result{}, err
	}
	var selection struct{ Kind, Key string }
	if r.ResourceID != "" || r.Generation == 0 || !contract.ValidAddonID(r.AddonID) || !contract.ValidName(r.OperationID) || observationObject(r.Arguments, "kind", "key") != nil || json.Unmarshal(r.Arguments, &selection) != nil || !contract.ValidName(selection.Kind) || !contract.ValidName(selection.Key) {
		return contract.Result{}, ErrForbidden
	}
	if g.HostSettings == nil {
		return contract.Result{}, ErrUnavailable
	}
	snap, err := g.HostSettings.Snapshot(ctx)
	if err != nil {
		return contract.Result{}, ErrUnavailable
	}
	if !snap.Policy.AllowsPreparation(r.AddonID, selection.Kind, selection.Key) {
		return contract.Result{}, ErrForbidden
	}
	src, ok := g.toolSource().(CapabilitySource)
	if !ok {
		return contract.Result{}, ErrUnavailable
	}
	caps, err := src.DeclaredCapabilities(ctx, r.AddonID, r.Generation)
	if err != nil {
		return contract.Result{}, err
	}
	def, ok := contract.PreparationFor(caps.ToolDefinitions, selection.Kind)
	if !ok || !slices.Contains(def.Preparation.Keys, selection.Key) {
		return contract.Result{}, ErrForbidden
	}
	r.Action = "act"
	r.Arguments, _ = json.Marshal(map[string]string{"tool": def.Name, "key": selection.Key})
	return g.actLocal(ctx, a, r)
}
