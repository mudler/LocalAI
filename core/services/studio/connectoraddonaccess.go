// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
)

// addonAllowed asks whether the user may use an add-on now. It is asked at
// every use and never remembered, so a change of access holds from the next
// call. A refusal is connectors.ErrForbidden. A check that cannot tell is
// gateway.ErrUnavailable: callers must neither go on nor switch a binding off.
func (c *Connectors) addonAllowed(ctx context.Context, user, addonID string) error {
	return checkAddonAccess(ctx, c.o.Access, user, addonID)
}

// checkAddonAccess is the one reading of an Access option, shared by the
// connectors and the triggers.
func checkAddonAccess(ctx context.Context, access func(context.Context, string, string) error, user, addonID string) error {
	err := addonAccessCause(ctx, access, user, addonID)
	if errors.Is(err, connectors.ErrForbidden) {
		return connectors.ErrForbidden
	}
	return err
}

// addonAccessCause is checkAddonAccess that keeps
// connectors.ErrNoAddonsFeature apart from the refusal of one add-on, for the
// reason that the owner of a binding reads. Every other caller gets the bare
// refusal of checkAddonAccess, the same as for an unknown add-on.
func addonAccessCause(ctx context.Context, access func(context.Context, string, string) error, user, addonID string) error {
	owner := principal(user)
	if access == nil || owner == AnonymousPrincipal {
		return nil
	}
	err := access(ctx, owner, addonID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, connectors.ErrNoAddonsFeature):
		return connectors.ErrNoAddonsFeature
	case errors.Is(err, connectors.ErrForbidden):
		return connectors.ErrForbidden
	}
	return fmt.Errorf("studio: check the access to an add-on: %w: %w", gateway.ErrUnavailable, err)
}

// ConnectorKinds lists what the running connector add-ons that the user may
// use serve, for the page that adds a binding.
func (c *Connectors) ConnectorKinds(ctx context.Context, user string) ([]ConnectorKind, error) {
	kinds, err := c.o.Transport.Kinds(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectorKind, 0, len(kinds))
	for _, k := range kinds {
		switch err := c.addonAllowed(ctx, user, k.AddonID); {
		case err == nil:
			out = append(out, k)
		case !errors.Is(err, connectors.ErrForbidden):
			return nil, err
		}
	}
	return out, nil
}

// ownerAllowed asks, for a binding of another person shared with user,
// whether its owner may still use the add-on: a shared binding lends the
// owner's account, which the owner may only use through the add-on. A refusal
// is the answer of a binding that does not exist; a check that cannot answer
// is unavailable. The user's own binding has nothing more to check.
func (c *Connectors) ownerAllowed(ctx context.Context, user string, b connectors.Binding) error {
	if b.Owner == principal(user) {
		return nil
	}
	err := c.addonAllowed(ctx, b.Owner, b.AddonID)
	if errors.Is(err, connectors.ErrForbidden) {
		return connectors.ErrNoCredential
	}
	return err
}
