// SPDX-License-Identifier: MIT
package files

import (
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// ErrAddonAccessUnavailable means the per-user add-on check could not answer.
// Nothing of the add-on is read then: an outage never opens a refused add-on.
var ErrAddonAccessUnavailable = errors.New("files: the access to the add-on cannot be checked now")

// AddonAccess says whether principal may use the add-on addonID now. false is
// a refusal; an error means the check cannot tell. It must read the allowlist
// at every call, so a change of access holds from the next read.
type AddonAccess func(ctx context.Context, principal, addonID string) (bool, error)

// WithAddonAccess sets the per-user add-on check of the reads of the add-on
// skill layer that do not pass the add-on gateway. Without it every user reads
// every add-on's skills, as when the server has no accounts.
func WithAddonAccess(fn AddonAccess) Option { return func(s *Service) { s.addonAccess = fn } }

// addonAllowed asks the per-user add-on check. A refusal is the error of an
// add-on that has no skills, so the answer does not tell that the add-on is
// installed.
func (s *Service) addonAllowed(ctx context.Context, principal, addonID string) error {
	if s.addonAccess == nil {
		return nil
	}
	ok, err := s.addonAccess(ctx, principal, addonID)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrAddonAccessUnavailable, err)
	case !ok:
		return workspace.ErrNotFound
	}
	return nil
}

// AddonSkillsGate is the store's gate (workspace.ChildGate) of the add-on
// skill layer for the check fn: a user sees, lists, reads and gets in the
// commands' view only the folders of the add-ons fn allows, in every chat.
// It is nil when fn is nil.
func AddonSkillsGate(fn AddonAccess) *workspace.ChildGate {
	if fn == nil {
		return nil
	}
	return &workspace.ChildGate{Folder: AddonSkillsPath, Allow: fn}
}
