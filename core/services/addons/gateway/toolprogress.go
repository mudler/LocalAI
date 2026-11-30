// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// ActionToolProgress asks the owner to check the installed generation's explicit opt-in before dispatch.
const ActionToolProgress = "host-tool-progress"

// ActionCreateProgress is an owner-side lookup: a create proposal's public
// ID is not the operation ID used by the provider for its reservation.
const ActionCreateProgress = "host-create-progress"

type createProgressResolver interface {
	CreateProgressOperation(contract.Actor, string, uint64, string) (string, bool)
}

func (g *Gateway) toolProgress(ctx context.Context, a contract.Actor, r contract.Request) (contract.Result, error) {
	var args struct{ Tool, Invocation string }
	if r.ResourceID != "" || observationObject(r.Arguments, "tool", "invocation") != nil || json.Unmarshal(r.Arguments, &args) != nil || args.Tool != contract.ToolProgressTool || !contract.ValidName(args.Invocation) {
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
	for _, d := range caps.ToolDefinitions {
		if !contract.IsProgressDefinition(d) {
			continue
		}
		op := args.Invocation
		if r.Action == ActionCreateProgress {
			resolver, ok := g.Proposals.(createProgressResolver)
			if !ok {
				return contract.Result{}, ErrUnavailable
			}
			op, ok = resolver.CreateProgressOperation(a, r.AddonID, r.Generation, args.Invocation)
			if !ok {
				return contract.Result{Payload: json.RawMessage(`{"progress":null}`)}, nil
			}
		}
		r.Action = "read"
		r.Arguments, _ = json.Marshal(map[string]string{"tool": d.Name, "invocation": op})
		return g.read(ctx, a, r)
	}
	return contract.Result{}, ErrForbidden
}
