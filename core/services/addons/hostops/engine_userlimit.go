// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/mudler/LocalAI/core/services/addons/userlimit"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The operations over the most accounts this server allows.
const (
	OpUsersLimitSet    = contract.OpUsersLimitSet
	OpUsersLimitClear  = contract.OpUsersLimitClear
	OpUsersLimitStatus = contract.OpUsersLimitStatus
)

// UserLimitStore holds the limit each add-on set; see userlimit.Manager.
type UserLimitStore interface {
	Set(addonID, key string, max int) error
	Clear(addonID string) error
	For(addonID string) int
}

// RegisterUserLimit registers users.limit.set, users.limit.clear and
// users.limit.status. All are System operations. set and clear need the apply
// scope; status needs only read and answers the value of the calling add-on,
// never that of another. The effective limit is the lowest of all add-ons. A
// nil store answers unavailable.
func RegisterUserLimit(b *Broker, store UserLimitStore, audit InstanceAudit) error {
	set := func(_ context.Context, call Call) (json.RawMessage, error) {
		var args struct {
			Max int `json:"max"`
		}
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return nil, err
		}
		if args.Max < userlimit.MinLimit || args.Max > userlimit.MaxLimit {
			return nil, fmt.Errorf("%w: max must be a whole number from %d to %d", ErrBadRequest, userlimit.MinLimit, userlimit.MaxLimit)
		}
		if store == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		if err := change(audit, OpUsersLimitSet, call, "max "+strconv.Itoa(args.Max), func() error {
			// The limit is bound to the package that sets it.
			if call.Credential.Key == "" {
				return errNotAllowed
			}
			return userLimitError(store.Set(call.AddonID, call.Credential.Key, args.Max))
		}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]int{"max": args.Max})
	}
	remove := func(_ context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if store == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		if err := change(audit, OpUsersLimitClear, call, "", func() error {
			return userLimitError(store.Clear(call.AddonID))
		}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]int{"max": 0})
	}
	status := func(_ context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if store == nil {
			return nil, errInstanceUnavailable
		}
		return json.Marshal(map[string]int{"max": store.For(call.AddonID)})
	}
	return registerAll(b,
		Spec{Op: OpUsersLimitSet, Scope: "apply", System: true, Handler: set},
		Spec{Op: OpUsersLimitClear, Scope: "apply", System: true, Handler: remove},
		Spec{Op: OpUsersLimitStatus, Scope: "read", System: true, Handler: status},
	)
}

func userLimitError(err error) error {
	switch {
	case errors.Is(err, userlimit.ErrForbidden):
		return errNotAllowed
	case errors.Is(err, userlimit.ErrRange):
		return fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return err
}
