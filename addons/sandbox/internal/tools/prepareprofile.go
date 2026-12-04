// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// ProfilePreparer warms the image of a profile of this release. Settings
// implement it when the add-on has profiles.
type ProfilePreparer interface {
	PrepareProfile(ctx context.Context, profile string)
}

// CustomPreparer takes in the custom profiles the host sends and warms the
// image of one of them.
type CustomPreparer interface {
	// SyncCustom takes in the set. It does not wait for slow work: it runs
	// within the action, so that the sets apply in the order they came.
	SyncCustom(ctx context.Context, set contract.CustomProfiles)
	PrepareCustom(ctx context.Context, profile string)
}

// preparation identifies a running background preparation. Requests that
// differ in their definitions are not the same work.
type preparation struct{ id, custom string }

// prepareProfile takes {key}, or {key, execution} where the host put the
// custom profiles in execution.
func (r *runtime) prepareProfile(env contract.Envelope, args map[string]json.RawMessage) (contract.Result, error) {
	bad := func() (contract.Result, error) { return contract.Result{}, protocol.ErrBadRequest }
	var id string
	if env.Authority.Actor.UserID == "" || env.Request.ResourceID == "" || !operationShape.MatchString(env.Request.OperationID) || json.Unmarshal(args["key"], &id) != nil || !contract.ValidProfileID(id) {
		return bad()
	}
	want := 2 // tool and key
	var set *contract.CustomProfiles
	if raw, ok := args[contract.ExecutionCallArgKey]; ok {
		var call contract.ExecutionCall
		if json.Unmarshal(raw, &call) != nil || !validCustom(call.Custom) {
			return bad()
		}
		set, want = call.Custom, 3
	}
	if len(args) != want {
		return bad()
	}
	_, declared := Execution().ProfileByID(id)
	switch {
	case declared:
		if set != nil {
			set.Selected = nil // only the key of the call is prepared
		}
	case set == nil || set.Selected == nil || set.Selected.ID != id:
		return bad()
	}

	var release ProfilePreparer
	var custom CustomPreparer
	if declared {
		release, _ = r.settings.(ProfilePreparer)
	}
	work := preparation{id: id}
	if set != nil {
		custom, _ = r.settings.(CustomPreparer)
		raw, err := json.Marshal(set)
		if err != nil {
			return contract.Result{}, err
		}
		work.custom = string(raw)
	}
	if custom != nil {
		// Not in the background: a late worker would bring back an older set,
		// which drops a newer profile and deletes its image.
		custom.SyncCustom(context.Background(), *set)
		if set.Selected == nil {
			custom = nil // nothing of the set to warm
		}
	}
	if release != nil || custom != nil {
		// Coalesce repeated selections without adding waiters to Delivery. The
		// actual digest and cache are resolved by Delivery on the add-on host.
		if _, active := r.preparing.LoadOrStore(work, struct{}{}); !active {
			go func() {
				defer r.preparing.Delete(work)
				if custom != nil {
					custom.PrepareCustom(context.Background(), id)
				}
				if release != nil {
					release.PrepareProfile(context.Background(), id)
				}
			}()
		}
	}
	return contract.Result{Payload: json.RawMessage(`{"ok":true}`)}, nil
}

// validCustom checks what only the host can send. Delivery checks the image
// again for every path.
func validCustom(set *contract.CustomProfiles) bool {
	if set == nil || len(set.Live) > sandboxpolicy.MaxCustomProfiles {
		return false
	}
	s := set.Selected
	return s == nil || contract.ValidProfileID(s.ID) && contract.ValidImageRef(s.Image)
}

// Snapshot scheduled work before reading Delivery. If the worker finishes in
// between, Delivery already has the newer state. Reading in reverse order
// could combine an old idle state with an already removed scheduling marker.
func (r *runtime) profileStates(ctx context.Context, pi ProfileInfo) []profiles.State {
	pending := map[string]bool{}
	r.preparing.Range(func(key, _ any) bool { pending[key.(preparation).id] = true; return true })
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
