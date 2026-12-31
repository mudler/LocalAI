// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const callPublishers = "trusted-publishers"
const PublisherBodyLimit = 512 << 10

type PublisherCall struct {
	Op   string          `json:"op"`
	ID   string          `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

func (c PublisherCall) action() string { return callPublishers + "-" + c.Op }
func (c PublisherCall) valid() bool {
	if len(c.Body) > PublisherBodyLimit {
		return false
	}
	switch c.Op {
	case "list":
		return c.ID == "" && len(c.Body) == 0
	case "save", "preview":
		return c.ID == ""
	case "remove":
		return len(c.ID) == 32
	}
	return false
}
func init() { markRead(callPublishers+"-list", callPublishers+"-preview") }
func forwardedPublisher(body []byte) bool {
	var w wireRequest
	return decode(bytes.NewReader(body), &w) == nil && w.Publishers != nil && w.exclusive() && w.Publishers.valid() && w.Request.Action == w.Publishers.action()
}
func (g *Gateway) checkPublisher(ctx context.Context, a contract.Actor, c PublisherCall) error {
	if !c.valid() || a.Mode != "named-user" || a.UserID == "" || a.UserID == "local-owner" || g.PublisherAdmin == nil {
		return ErrForbidden
	}
	session := strings.HasPrefix(a.CredentialID, "session:")
	if !session && !strings.HasPrefix(a.CredentialID, "key:") {
		return ErrForbidden
	}
	if c.Op != "list" && (!session || !HumanSurfaceOf(ctx)) {
		return ErrForbidden
	}
	return ClassifyCheck(g.PublisherAdmin(ctx, a))
}
func (g *Gateway) Publishers(ctx context.Context, a contract.Actor, c PublisherCall) (json.RawMessage, error) {
	if err := g.admit(mutation(c.action())); err != nil {
		return nil, err
	}
	if g.Forward == nil {
		return g.publisherLocal(ctx, a, c)
	}
	if e := g.checkPublisher(ctx, a, c); e != nil {
		return nil, e
	}
	return forward[json.RawMessage, hostGrantsReply](ctx, g.Forward, a, ownerCall{need: callPublishers, reason: "Publisher policy unavailable", action: c.action(), limit: 2 << 20}, wireRequest{Publishers: &c})
}
func (g *Gateway) publisherLocal(ctx context.Context, a contract.Actor, c PublisherCall) (json.RawMessage, error) {
	if e := g.checkPublisher(ctx, a, c); e != nil {
		return nil, e
	}
	s := g.PublisherStore
	if s == nil {
		return nil, ErrUnavailable
	}
	var out any
	var e error
	switch c.Op {
	case "list":
		var snap publishers.Snapshot
		snap, e = s.Snapshot()
		list := make([]publishers.Publisher, 0, len(snap.Profiles))
		for _, p := range snap.Profiles {
			list = append(list, p.Publisher)
		}
		out = struct {
			Revision   uint64                 `json:"revision"`
			Publishers []publishers.Publisher `json:"publishers"`
		}{snap.Revision, list}
	case "preview":
		var d publishers.Draft
		if !strictBody(c.Body, &d) {
			e = publishers.ErrInvalid
			break
		}
		var r publishers.Review
		r, e = s.Preview(a.UserID, d)
		out = struct {
			publishers.Publisher
			Revision    uint64 `json:"revision"`
			ReviewToken string `json:"reviewToken"`
		}{r.Publisher, r.Revision, r.ReviewToken}
	case "save":
		var in publishers.Enrollment
		if !strictBody(c.Body, &in) {
			e = publishers.ErrInvalid
			break
		}
		out, e = s.Save(a.UserID, in)
	case "remove":
		var in struct {
			Revision uint64 `json:"revision"`
		}
		if !strictBody(c.Body, &in) || in.Revision == 0 {
			e = publishers.ErrInvalid
			break
		}
		in.Revision, e = s.Remove(a.UserID, c.ID, in.Revision)
		out = in
	}
	switch {
	case e == nil:
		return json.Marshal(out)
	case errors.Is(e, publishers.ErrInvalid):
		return nil, hgErr(400, "invalid_publisher", "Invalid publisher details or trusted root")
	case errors.Is(e, publishers.ErrFingerprint):
		return nil, hgErr(400, "fingerprint_mismatch", "Fingerprint does not match. Check it with the publisher")
	case errors.Is(e, publishers.ErrChanged):
		return nil, hgErr(409, "policy_changed", "Publisher policy changed. Review again")
	default:
		return nil, hgErr(503, "publisher_unavailable", "Publisher policy unavailable")
	}
}
