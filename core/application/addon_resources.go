// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// addonResourceRegistry is hostops.ResourceRegistry over the access policy: a
// resource that an add-on registers for a person is a record the person owns,
// with no step in the add-on, so it shows in their resource choices for a
// saved agent like one made through the add-on's create tool.
type addonResourceRegistry struct{ a *Application }

func (r addonResourceRegistry) policy() (*policy.Policy, error) {
	if p := r.a.addonPolicy; p != nil {
		return p, nil
	}
	return nil, hostops.Refusal("resources cannot be registered on this server now")
}

// refused maps what the policy says to what an add-on may read.
func (addonResourceRegistry) refused(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, policy.ErrQuota):
		return hostops.Refusal("the person has the most resources this server allows")
	case errors.Is(err, policy.ErrForbidden):
		return hostops.ErrForbidden
	}
	return err
}

func (r addonResourceRegistry) Register(ctx context.Context, actor contract.Actor, addonID, id, ref string) (bool, error) {
	p, err := r.policy()
	if err != nil {
		return false, err
	}
	// The record has nothing to create in the add-on, which keeps its own data.
	_, existed := p.Key(id)
	if _, err := p.CreateWithID(ctx, actor, addonID, id, ref, func(context.Context, policy.ResourceKey) error { return nil }); err != nil {
		return false, r.refused(err)
	}
	return !existed, nil
}

func (r addonResourceRegistry) Release(ctx context.Context, actor contract.Actor, addonID, id, operationID string) (bool, error) {
	p, err := r.policy()
	if err != nil {
		return false, err
	}
	key := policy.ResourceKey{AddonID: addonID, ResourceID: id}
	// The policy answers a resource that is not there, one that is not the
	// person's and one of another add-on the same way, so none of them is told
	// apart here.
	if _, err := p.RoleOf(ctx, actor, key); err != nil {
		if errors.Is(err, policy.ErrForbidden) {
			return false, nil
		}
		return false, r.refused(err)
	}
	done := p.Track(key)
	defer done()
	if err := p.BeginDelete(ctx, actor, key, operationID); err != nil {
		if errors.Is(err, policy.ErrForbidden) {
			return false, nil // the person may use it but does not own it
		}
		_ = p.AbortDelete(key)
		return false, r.refused(err)
	}
	if err := p.ConfirmDelete(key); err != nil {
		_ = p.AbortDelete(key)
		return false, r.refused(err)
	}
	if err := p.FinishDelete(key); err != nil {
		return false, r.refused(err)
	}
	return true, nil
}
