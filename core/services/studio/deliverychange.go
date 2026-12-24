// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A change of where an add-on may reach the person, asked for in a chat. The
// delivery tool only proposes it, as a change proposal of the kind delivery;
// the person confirms it, and only that confirmation grants or removes the
// place. No approval mode applies: the change is written only under a context
// that WithDeliveryConfirm marked, which the confirmation of the web card and
// the answer of the owner in a messaging app do, and nothing else.

// MessagingAddon is an add-on that can send messages to a person.
type MessagingAddon struct{ ID, Name string }

type deliveryConfirmKey struct{}

// DeliveryConfirmation is what a confirmed delivery change did.
type DeliveryConfirmation struct {
	// Place is the ID of the place that got the line of the host, "" when no
	// line was sent. Failed says that it did not arrive.
	Place  string
	Failed bool
}

// WithDeliveryConfirm marks ctx as the person's own confirmation of a
// delivery change. Only a caller that has checked that may use it: the web
// route after its browser session check, and the answer of the owner in a
// messaging app.
func WithDeliveryConfirm(ctx context.Context) context.Context {
	ctx, _ = withDeliveryResult(ctx)
	return ctx
}

func withDeliveryResult(ctx context.Context) (context.Context, *DeliveryConfirmation) {
	out := &DeliveryConfirmation{}
	return context.WithValue(ctx, deliveryConfirmKey{}, out), out
}

var errDeliveryNotConfirmed = errors.New("only the person can confirm a change of where an add-on reaches them")

// The operations of a delivery change.
const (
	deliveryAdd    = "add"
	deliveryRemove = "remove"
)

// deliveryItem is one place as the person reads it. It holds no chat ID.
type deliveryItem struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type"`
	Bot  string `json:"bot,omitempty"`
	// Answer is who may answer there. It is set only when that is what
	// changes.
	Answer string `json:"answer,omitempty"`
}

// deliveryContent is the content of a delivery proposal. The interface draws
// the confirmation from it.
type deliveryContent struct {
	Op        string `json:"op"`
	Addon     string `json:"addon"`
	AddonName string `json:"addonName"`
	// Place is the ID of the place, as Places lists it.
	Place  string       `json:"place"`
	Item   deliveryItem `json:"item"`
	Answer string       `json:"answer,omitempty"`
	// OldAnswer is who may answer there now, when the add-on already sends
	// there and only that changes.
	OldAnswer string `json:"oldAnswer,omitempty"`
	// Defaults are the bots of the default connections, which go on getting
	// messages after a removal.
	Defaults []string       `json:"defaults,omitempty"`
	Before   []deliveryItem `json:"before"`
	After    []deliveryItem `json:"after"`
	// State is what the grants and the connection were at the proposal: a
	// confirmation after either changed is refused.
	State string `json:"state"`
}

const maxDeliveryContent = 32 << 10

// stillSends is the line of a removal: what may still send there or
// elsewhere. A chat that others read hears of no other connection by name.
func (c deliveryContent) stillSends(v hostmsg.Voice, shared bool) string {
	switch {
	case len(c.Defaults) == 0:
		return v.T("delivery.still", "addon", c.AddonName)
	case shared:
		return v.T("delivery.still_shared", "addon", c.AddonName)
	}
	return v.T("delivery.still_default", "bots", strings.Join(c.Defaults, ", "), "addon", c.AddonName)
}

func parseDeliveryContent(content string) (deliveryContent, error) {
	var in deliveryContent
	if err := json.Unmarshal([]byte(content), &in); err != nil {
		return in, errors.New("the content of a delivery change is JSON")
	}
	if (in.Op != deliveryAdd && in.Op != deliveryRemove) || in.Addon == "" || in.Place == "" {
		return in, errors.New("a delivery change needs an operation, an add-on and a place")
	}
	return in, nil
}

func (c *Changes) deliveryKind() proposals.Kind {
	s := c.s
	return proposals.Kind{
		Name:      contract.ChangeDelivery,
		Sensitive: true,
		Internal:  true,
		MaxBytes:  maxDeliveryContent,
		Path: func(a proposals.Aim) (string, error) {
			if a.Scope != contract.ScopeUser || a.Target == "" {
				return "", fmt.Errorf("%w: a delivery change belongs to the user", proposals.ErrBadTarget)
			}
			return "delivery/" + a.Target, nil
		},
		Check: func(in proposals.CheckInput) error {
			_, err := parseDeliveryContent(in.Content)
			return err
		},
		Dest: &proposals.Destination{
			Prepare: func(ctx context.Context, in proposals.ApplyInput) error {
				return s.checkDeliveryChange(ctx, in)
			},
			Apply: func(ctx context.Context, in proposals.ApplyInput) error {
				return s.applyDeliveryChange(ctx, in)
			},
			Undo: func(context.Context, proposals.ApplyInput) error {
				return errors.New("ask to change it again, or use the add-on's page")
			},
		},
	}
}

// deliveryState is a fingerprint of what the person is shown: the places of
// one add-on with their names and connections, and for the place of the change
// its name, whether anyone verified it and the connection. It is JSON, so that
// no name can pass for a separator.
func (c *Connectors) deliveryState(ctx context.Context, owner, addonID, binding, place string) (string, error) {
	d, _, err := c.o.AddonActions.Get(ctx, owner, addonID)
	if err != nil {
		return "", err
	}
	var parts [][]string
	for _, conn := range d.Places() {
		name := ""
		if b, err := c.o.Store.GetBinding(ctx, conn.Binding); err == nil {
			name = b.Name
		}
		for _, p := range conn.Places {
			parts = append(parts, []string{conn.Binding, name, p.Chat, p.Label, p.Answer, p.Nonce, strconv.FormatBool(p.Receives)})
		}
	}
	slices.SortFunc(parts, slices.Compare[[]string])
	if binding != "" && binding != delegations.InboxPlace {
		b, err := c.o.Store.GetBinding(ctx, binding)
		if err != nil {
			return "", err
		}
		target := []string{b.ID, b.Name, b.AddonID, b.Kind, strconv.FormatBool(b.Enabled)}
		listed, _, err := c.Places(ctx, owner, PlaceQuery{AddonID: addonID})
		if err != nil {
			return "", err
		}
		if i := slices.IndexFunc(listed, func(p Place) bool { return p.ID == place }); i >= 0 {
			target = append(target, listed[i].Name, listed[i].Type, strconv.FormatBool(listed[i].Unverified))
		}
		parts = append(parts, target)
	}
	raw, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]), nil
}

// bindingOfPlace is the connection of the place, as granted or listed now.
func (c *Connectors) bindingOfPlace(ctx context.Context, owner, addonID, place string) (string, error) {
	if place == PlaceInboxID {
		return delegations.InboxPlace, nil
	}
	d, _, err := c.o.AddonActions.Get(ctx, owner, addonID)
	if err != nil {
		return "", err
	}
	if b, _, ok := grantedPlace(d, place); ok {
		return b, nil
	}
	p, err := c.listedPlace(ctx, owner, addonID, place)
	return p.Binding, err
}

func (c *Connectors) messagingAddon(ctx context.Context, owner, addonID string) error {
	if c.o.MessagingAddons == nil || c.o.AddonActions == nil {
		return errors.New("add-on delivery is not available on this server")
	}
	list, err := c.o.MessagingAddons(ctx, owner)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(a MessagingAddon) bool { return a.ID == addonID }) {
		return errors.New("that add-on cannot send you messages")
	}
	return nil
}

// checkDeliveryChange says whether the change can still be made as it was
// shown to the person.
func (s *Service) checkDeliveryChange(ctx context.Context, in proposals.ApplyInput) error {
	conns := s.connectors
	content, err := parseDeliveryContent(in.Proposal.Content)
	if err != nil {
		return err
	}
	if conns == nil {
		return errors.New("connections to messaging apps are off on this server")
	}
	// Asked again here: the account may have lost the right since the
	// proposal.
	if s.d.Users != nil {
		u, err := s.d.Users(ctx, in.Owner)
		if err != nil || (s.d.Allowed != nil && !s.d.Allowed(u, auth.FeatureConnectors)) {
			return errors.New("connections are not enabled for this account")
		}
	}
	// Taking a place back stays possible after the add-on stopped sending.
	if content.Op == deliveryAdd {
		if err := conns.messagingAddon(ctx, in.Owner, content.Addon); err != nil {
			return err
		}
	}
	binding := ""
	if content.Op == deliveryAdd {
		if binding, err = conns.bindingOfPlace(ctx, in.Owner, content.Addon, content.Place); err != nil {
			return fmt.Errorf("%w: the place is not available any more", ErrTargetChanged)
		}
	}
	state, err := conns.deliveryState(ctx, in.Owner, content.Addon, binding, content.Place)
	if err != nil {
		return err
	}
	if state != content.State {
		return ErrTargetChanged
	}
	return nil
}

func (s *Service) applyDeliveryChange(ctx context.Context, in proposals.ApplyInput) error {
	done, ok := ctx.Value(deliveryConfirmKey{}).(*DeliveryConfirmation)
	if !ok {
		return errDeliveryNotConfirmed
	}
	conns := s.connectors
	content, err := parseDeliveryContent(in.Proposal.Content)
	if err != nil {
		return err
	}
	if content.Op == deliveryRemove {
		return conns.RemovePlace(ctx, in.Owner, content.Addon, content.Place)
	}
	d, _, err := conns.o.AddonActions.Get(ctx, in.Owner, content.Addon)
	if err != nil {
		return err
	}
	_, _, had := grantedPlace(d, content.Place)
	if _, _, err := conns.GrantPlace(ctx, in.Owner, content.Addon, PlaceChoice{PlaceID: content.Place, Answer: content.Answer,
		// A change of who may answer alone adds nothing.
		Receives: content.OldAnswer == ""}); err != nil {
		return err
	}
	if !had {
		done.Place = content.Place
		done.Failed = !conns.tellNewPlace(context.WithoutCancel(ctx), in.Owner, content)
	}
	return nil
}

// tellNewPlace sends the one line of the host to a place that was just added,
// which also tests it. It says whether the line left or waits to leave.
func (c *Connectors) tellNewPlace(ctx context.Context, owner string, content deliveryContent) bool {
	if content.Place == PlaceInboxID {
		n := c.svc.Notifier()
		if n == nil {
			return false
		}
		text := hostmsg.Voice{}.T("delivery.arrived", "name", content.AddonName)
		_, err := n.Add(ctx, notify.Notification{Principal: owner, Origin: content.Addon, Source: notify.SourceAddon,
			Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Title: text,
			Code: "addon.notice", Params: map[string]any{"addon": content.Addon, "name": content.AddonName}})
		return err == nil
	}
	got, err := c.sendTest(ctx, owner, content.Addon, PlaceChoice{PlaceID: content.Place}, func(v hostmsg.Voice) string {
		return neutralMentions.ReplaceAllString(v.T("delivery.arrived", "name", content.AddonName), "${1}\u200b${2}")
	})
	if err != nil {
		c.log.Warn("studio: could not send the first line to a new place", "addon", content.Addon, "error", err)
		return false
	}
	return got.Queued || got.OK
}
