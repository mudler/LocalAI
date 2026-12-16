// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mudler/LocalAI/core/services/addons/setupstate"
)

// The setup operations.
const (
	OpSetupComplete = "setup.complete"
	OpSetupReopen   = "setup.reopen"
)

// SetupStore keeps whether the setup of an add-on is done; see
// setupstate.Manager.
type SetupStore interface {
	Complete(addonID, key string) error
	Reopen(addonID, key string) error
}

// RegisterSetup registers setup.complete and setup.reopen. Both are System
// operations with no argument: the add-on and its package come from the
// credential, and the page from the manifest. Neither is idempotent, as the
// last of a complete and a reopen wins. A nil store answers unavailable.
func RegisterSetup(b *Broker, store SetupStore, audit InstanceAudit) error {
	handler := func(op string, pending bool) func(context.Context, Call) (json.RawMessage, error) {
		return func(_ context.Context, call Call) (json.RawMessage, error) {
			if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
				return nil, err
			}
			if store == nil {
				return nil, errInstanceUnavailable
			}
			if call.Uncommitted {
				return nil, errNotCommitted
			}
			if err := change(audit, op, call, "", func() error {
				// The state is bound to the package that sets it.
				key := call.Credential.Key
				if key == "" {
					return errNotAllowed
				}
				if pending {
					return setupError(store.Reopen(call.AddonID, key))
				}
				return setupError(store.Complete(call.AddonID, key))
			}); err != nil {
				return nil, err
			}
			return json.Marshal(map[string]bool{"pending": pending})
		}
	}
	return registerAll(b,
		Spec{Op: OpSetupComplete, Scope: "apply", System: true, Handler: handler(OpSetupComplete, false)},
		Spec{Op: OpSetupReopen, Scope: "apply", System: true, Handler: handler(OpSetupReopen, true)},
	)
}

func setupError(err error) error {
	switch {
	case errors.Is(err, setupstate.ErrHeld):
		return Refuse("another add-on holds the setup page")
	case errors.Is(err, setupstate.ErrForbidden):
		return errNotAllowed
	}
	return err
}
