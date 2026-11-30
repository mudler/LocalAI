// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

func (r *runtime) prepareProfile(env contract.Envelope, args map[string]json.RawMessage) (contract.Result, error) {
	var id string
	if env.Authority.Actor.UserID == "" || env.Request.ResourceID == "" || !operationShape.MatchString(env.Request.OperationID) || len(args) != 2 || json.Unmarshal(args["profile"], &id) != nil || !contract.ValidProfileID(id) {
		return contract.Result{}, protocol.ErrBadRequest
	}
	if _, known := Execution().ProfileByID(id); !known {
		return contract.Result{}, protocol.ErrBadRequest
	}
	if p, ok := r.settings.(interface{ PrepareProfile(context.Context, string) }); ok {
		// Coalesce repeated selections without adding waiters to Delivery. The
		// actual digest and cache are resolved by Delivery on the add-on host.
		if _, active := r.preparing.LoadOrStore(id, struct{}{}); !active {
			go func() {
				defer r.preparing.Delete(id)
				p.PrepareProfile(context.Background(), id)
			}()
		}
	}
	return contract.Result{Payload: json.RawMessage(`{"ok":true}`)}, nil
}

// Snapshot scheduled work before reading Delivery. If the worker finishes in
// between, Delivery already has the newer state. Reading in reverse order
// could combine an old idle state with an already removed scheduling marker.
func (r *runtime) profileStates(ctx context.Context, pi ProfileInfo) []profiles.State {
	pending := map[string]bool{}
	r.preparing.Range(func(key, _ any) bool { pending[key.(string)] = true; return true })
	states := pi.ProfileStates(ctx)
	if len(pending) == 0 {
		return states
	}
	states = slices.Clone(states)
	for i, s := range states {
		// A prior failed pull may be about to retry. Keep polling until the
		// worker returns (including a refusal inside the retry backoff).
		if pending[s.ID] && (s.Phase == profiles.PhaseIdle || s.Phase == profiles.PhaseFailed) {
			states[i].Phase = profiles.PhasePulling
			states[i].Error = ""
		}
	}
	return states
}
