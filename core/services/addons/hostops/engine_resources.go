// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The operations that make the host know a resource the add-on keeps itself.
const (
	OpResourcesRegister = contract.ResourceRegisterOp
	OpResourcesRelease  = contract.ResourceReleaseOp
)

// ResourceRegistry is the host's record of the resources of add-ons, as these
// operations need it. The application implements it over the access policy;
// the policy itself is not imported here.
type ResourceRegistry interface {
	// Register records the resource id of the add-on for the actor as its
	// owner. A repeat with the same id and ref records nothing and says
	// created is false.
	Register(ctx context.Context, actor contract.Actor, addonID, id, ref string) (created bool, err error)
	// Release removes the record of a resource the actor owns. released is
	// false when the actor owns no such resource of the add-on.
	Release(ctx context.Context, actor contract.Actor, addonID, id, operationID string) (released bool, err error)
}

// ResourceHost is what the resource operations need.
type ResourceHost struct {
	Registry ResourceRegistry
	Audit    InstanceAudit
}

var registeredResourceID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// RegisteredResourceID is the resource ID the host gives to the key an add-on
// registered for a person. It depends on nothing the add-on can choose besides
// the key, so a repeat of the call is one resource, and one person's key never
// names another person's resource. The shape is the one of a resource the host
// makes itself: "r" and 31 hex digits.
func RegisteredResourceID(actor contract.Actor, addonID, key string) string {
	sum := sha256.Sum256([]byte("register\x00" + actor.Mode + "\x00" + actor.UserID + "\x00" + addonID + "\x00" + key))
	return "r" + hex.EncodeToString(sum[:])[:31]
}

// registerRef binds the record to the add-on and its key; the policy stores it
// to tell a repeat from a clash.
func registerRef(addonID, key string) string {
	sum := sha256.Sum256([]byte(addonID + "\x00" + key))
	return hex.EncodeToString(sum[:])
}

// RegisterResources registers resources.register and resources.release. Both
// act for the person of a live request, with the feature of using add-ons, and
// never for a request that has no person. A nil registry answers unavailable.
func RegisterResources(b *Broker, h *ResourceHost) error {
	register := func(ctx context.Context, call Call) (json.RawMessage, error) {
		var args contract.RegisterResourceRequest
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return nil, err
		}
		if call.Actor == (contract.Actor{}) {
			return nil, fmt.Errorf("%w: resources.register needs a live request of a person", ErrBadRequest)
		}
		if !contract.ValidRegisterKey(args.Key) {
			return nil, fmt.Errorf("%w: key must be 1 to %d characters of printable text", ErrBadRequest, contract.MaxRegisterKey)
		}
		if h == nil || h.Registry == nil {
			return nil, errInstanceUnavailable
		}
		id := RegisteredResourceID(call.Actor, call.AddonID, args.Key)
		var created bool
		if err := change(h.Audit, OpResourcesRegister, call, id, func() error {
			var err error
			created, err = h.Registry.Register(ctx, call.Actor, call.AddonID, id, registerRef(call.AddonID, args.Key))
			return err
		}); err != nil {
			return nil, err
		}
		return json.Marshal(contract.RegisterResourceResult{ResourceID: id, Created: created})
	}
	release := func(ctx context.Context, call Call) (json.RawMessage, error) {
		var args contract.ReleaseResourceRequest
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return nil, err
		}
		if call.Actor == (contract.Actor{}) {
			return nil, fmt.Errorf("%w: resources.release needs a live request of a person", ErrBadRequest)
		}
		if !registeredResourceID.MatchString(args.ResourceID) {
			return nil, fmt.Errorf("%w: resourceId must be a resource ID", ErrBadRequest)
		}
		if h == nil || h.Registry == nil {
			return nil, errInstanceUnavailable
		}
		var released bool
		if err := change(h.Audit, OpResourcesRelease, call, args.ResourceID, func() error {
			var err error
			released, err = h.Registry.Release(ctx, call.Actor, call.AddonID, args.ResourceID, call.OperationID)
			return err
		}); err != nil {
			return nil, err
		}
		return json.Marshal(contract.ReleaseResourceResult{Released: released})
	}
	return registerAll(b,
		Spec{Op: OpResourcesRegister, Scope: "read", Feature: featureAddons, Handler: register},
		Spec{Op: OpResourcesRelease, Scope: "read", Feature: featureAddons, Handler: release},
	)
}
