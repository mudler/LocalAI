// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"net/http"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// callAccessRemoved is the capability of an owner that stops the work of a
// user who lost add-ons, and the action of the call.
const callAccessRemoved = "access-removed"

// reasonAccessRemovedUnsupported is the 503 reason of an owner without it.
const reasonAccessRemovedUnsupported = "the add-on owner cannot stop the work of a user who lost an add-on; upgrade the owner"

// maxAccessRemoved bounds the add-ons of one call.
const maxAccessRemoved = 1024

// AccessRemovedCall names a user and the add-ons the user may no longer use.
type AccessRemovedCall struct {
	UserID string   `json:"userId"`
	Addons []string `json:"addons"`
}

func (c AccessRemovedCall) valid() bool {
	if c.UserID == "" || len(c.UserID) > 256 || len(c.Addons) == 0 || len(c.Addons) > maxAccessRemoved {
		return false
	}
	for _, id := range c.Addons {
		if !contract.ValidAddonID(id) {
			return false
		}
	}
	return true
}

// AccessRevoker stops what a user runs on add-ons the user may no longer use:
// the admitted work and the job leases. Only the owner holds one, since only
// the owner runs the add-ons.
type AccessRevoker interface {
	AccessRemoved(ctx context.Context, userID string, addons []string) error
}

// accessRemovedReply is the reply of the call: it carries no data.
type accessRemovedReply struct {
	Done bool `json:"done"`
}

func (r *accessRemovedReply) open() (struct{}, bool, error) { return struct{}{}, r.Done, nil }

// AccessRemoved stops, on the owner, the work of a user on the add-ons that
// an administrator just took away. Call it after the change is saved: the
// owner stops what runs, and what starts later reads the saved change. A
// frontend forwards it; the owner checks that admin is an administrator. A
// list without add-ons does nothing.
func (g *Gateway) AccessRemoved(ctx context.Context, admin contract.Actor, userID string, addons []string) error {
	if len(addons) == 0 && userID != "" {
		return nil
	}
	call := AccessRemovedCall{UserID: userID, Addons: addons}
	if !call.valid() {
		return ErrForbidden
	}
	if e := g.revalidate(ctx, admin); e != nil {
		return e
	}
	if g.Forward != nil {
		oc := ownerCall{need: callAccessRemoved, reason: reasonAccessRemovedUnsupported, action: callAccessRemoved, limit: 1 << 10}
		_, e := forward[struct{}, accessRemovedReply](ctx, g.Forward, admin, oc, wireRequest{AccessRemoved: &call})
		return e
	}
	return g.accessRemovedLocal(ctx, admin, call)
}

func (g *Gateway) accessRemovedLocal(ctx context.Context, admin contract.Actor, call AccessRemovedCall) error {
	if !call.valid() {
		return ErrForbidden
	}
	// The administrator check of the host, the one that guards the host
	// settings: the call reads no add-on, it stops work.
	if g.HostSettingsAdmin == nil {
		return ErrForbidden
	}
	if e := ClassifyCheck(g.HostSettingsAdmin(ctx, admin)); e != nil {
		return e
	}
	if g.AccessRevoker == nil {
		return ErrUnavailable
	}
	// A revocation that did not finish is never a refusal of the
	// administrator: the change stands and the work may still run.
	if e := g.AccessRevoker.AccessRemoved(ctx, call.UserID, call.Addons); e != nil {
		return ErrUnavailable
	}
	return nil
}

// accessRemovedLocalReply runs a forwarded call on the owner and writes the
// reply envelope.
func (g *Gateway) accessRemovedLocalReply(ctx context.Context, w http.ResponseWriter, admin contract.Actor, call AccessRemovedCall) {
	writeReply(w, g.accessRemovedLocal(ctx, admin, call), accessRemovedReply{Done: true}, func(error) (any, bool) { return nil, false })
}
