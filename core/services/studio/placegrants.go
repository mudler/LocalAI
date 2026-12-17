// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The grants of places to add-ons. The choice of a place is the permission, so
// only a request of the signed-in person in their own browser session, or
// their own confirmation, may call these. Nothing here is a host operation of
// an add-on or a tool of an agent or a model, and none may be made of it.

// MaxGrantedPlaces bounds the places of one add-on for one person.
const MaxGrantedPlaces = 32

// PlaceChoice is the place that a person picks.
type PlaceChoice struct {
	// PlaceID is the ID of a place that Places lists, or of one already
	// granted. It is empty for a chat that the person typed.
	PlaceID string
	// Binding and Chat are a connection of the person and the chat ID they
	// typed.
	Binding, Chat string
	// Answer is one of the delegations.Answer* values; empty is AnswerMe.
	Answer string
}

// PlaceIDOf is the ID of the place of a chat, as Places lists it.
func PlaceIDOf(binding, chat string) string {
	if binding == delegations.InboxPlace {
		return PlaceInboxID
	}
	return placeID(binding, chat)
}

// GrantPlace lets the add-on post to a place of owner, or changes who may
// answer there. It returns the delegation as stored and the ID of the place.
func (c *Connectors) GrantPlace(ctx context.Context, owner, addonID string, in PlaceChoice) (delegations.Delegation, string, error) {
	var none delegations.Delegation
	owner = principal(owner)
	store := c.o.AddonActions
	if store == nil {
		return none, "", delegations.ErrUnavailable
	}
	switch in.Answer {
	case "":
		in.Answer = delegations.AnswerMe
	case delegations.AnswerMe, delegations.AnswerVerified, delegations.AnswerEveryone:
	default:
		return none, "", fmt.Errorf("%w: unknown answer choice", connectors.ErrInvalid)
	}
	if addonID == "" {
		return none, "", fmt.Errorf("%w: no add-on", connectors.ErrInvalid)
	}
	d, _, err := store.Get(ctx, owner, addonID)
	if err != nil {
		return none, "", err
	}
	binding, place, err := c.choosePlace(ctx, owner, addonID, d, in)
	if err != nil {
		return none, "", err
	}
	place.Answer = in.Answer
	d, err = store.ChangePlaces(ctx, owner, addonID, c.o.Clock(), func(list []delegations.Connection) ([]delegations.Connection, error) {
		total := 0
		for _, conn := range list {
			total += len(conn.Places)
		}
		i := slices.IndexFunc(list, func(conn delegations.Connection) bool { return conn.Binding == binding })
		if i < 0 {
			list, i = append(list, delegations.Connection{Binding: binding}), len(list)
		}
		if j := slices.IndexFunc(list[i].Places, func(p delegations.GrantedPlace) bool { return p.Chat == place.Chat }); j >= 0 {
			// The same grant goes on: its messages stay answerable.
			place.Nonce = list[i].Places[j].Nonce
			list[i].Places[j] = place
		} else if total >= MaxGrantedPlaces {
			return nil, fmt.Errorf("%w: at most %d places", connectors.ErrInvalid, MaxGrantedPlaces)
		} else {
			list[i].Places = append(list[i].Places, place)
		}
		return list, nil
	})
	if err != nil {
		return none, "", err
	}
	return d, PlaceIDOf(binding, place.Chat), nil
}

// choosePlace checks the choice against what the person owns.
func (c *Connectors) choosePlace(ctx context.Context, owner, addonID string, d delegations.Delegation, in PlaceChoice) (string, delegations.GrantedPlace, error) {
	var none delegations.GrantedPlace
	if in.PlaceID != "" {
		if in.Binding != "" || in.Chat != "" {
			return "", none, fmt.Errorf("%w: give a place or a typed chat", connectors.ErrInvalid)
		}
		// A granted one is changed without asking the platforms again.
		for _, conn := range d.Places() {
			for _, p := range conn.Places {
				if PlaceIDOf(conn.Binding, p.Chat) == in.PlaceID {
					return conn.Binding, p, nil
				}
			}
		}
		if in.PlaceID == PlaceInboxID {
			return delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace}, nil
		}
		places, _, err := c.Places(ctx, owner, PlaceQuery{AddonID: addonID})
		if err != nil {
			return "", none, err
		}
		i := slices.IndexFunc(places, func(p Place) bool { return p.ID == in.PlaceID })
		if i < 0 {
			return "", none, connectors.ErrNotFound
		}
		if places[i].State != PlaceOK {
			return "", none, fmt.Errorf("%w: the place is unavailable", connectors.ErrInvalid)
		}
		return places[i].Binding, delegations.GrantedPlace{Chat: places[i].Chat, Label: places[i].Name}, nil
	}
	if in.Chat == "" || len(in.Chat) > contract.MaxConnectorSender || strings.TrimSpace(in.Chat) != in.Chat || strings.IndexFunc(in.Chat, unicode.IsControl) >= 0 {
		return "", none, fmt.Errorf("%w: not a chat ID", connectors.ErrInvalid)
	}
	b, err := c.o.Store.GetBinding(ctx, in.Binding)
	if errors.Is(err, connectors.ErrNotFound) || (err == nil && principal(b.Owner) != owner) {
		// Somebody else's connection and a missing one read the same.
		return "", none, connectors.ErrNotFound
	}
	if err != nil {
		return "", none, err
	}
	if !b.Enabled || !c.canReceiveReports(ctx, b) {
		return "", none, fmt.Errorf("%w: the connection cannot take messages", connectors.ErrInvalid)
	}
	place := delegations.GrantedPlace{Chat: in.Chat}
	if ch, ok := b.FindChannel(in.Chat); ok && ch.Label != ch.ID {
		place.Label = ch.Label
	}
	return b.ID, place, nil
}

// PlaceTest is how a test message to a place went.
type PlaceTest struct {
	delegations.Delivery
	// Queued says that the message waits for the limit of the connection, so
	// its result is not known yet.
	Queued bool
}

// TestPlace sends the one test line of the host to a chat of owner, which
// need not be granted, and says how it went. It grants nothing. For a granted
// place the result is also kept as its last delivery. The LocalAI inbox is no
// chat: it is ErrInvalid here.
//
// Like GrantPlace, only a request of the person may lead here.
func (c *Connectors) TestPlace(ctx context.Context, owner, addonID string, in PlaceChoice) (PlaceTest, error) {
	var none PlaceTest
	owner = principal(owner)
	store := c.o.AddonActions
	if store == nil {
		return none, delegations.ErrUnavailable
	}
	d, _, err := store.Get(ctx, owner, addonID)
	if err != nil {
		return none, err
	}
	bindingID, place, err := c.choosePlace(ctx, owner, addonID, d, in)
	if err != nil {
		return none, err
	}
	if bindingID == delegations.InboxPlace {
		return none, fmt.Errorf("%w: the inbox takes no chat message", connectors.ErrInvalid)
	}
	// Stored while the place is granted; the store ignores any other.
	var destination string
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			if conn.Binding == bindingID && p.Chat == place.Chat {
				_, destination = d.PlaceSelectors(conn.Binding, p)
			}
		}
	}
	keep := func(v delegations.Delivery) {
		if destination == "" {
			return
		}
		if err := store.RecordDelivery(context.WithoutCancel(ctx), owner, addonID, destination, v); err != nil {
			c.log.Warn("studio: could not keep how a test message went", "addon", addonID, "error", err)
		}
	}
	// A granted place is not checked again by choosePlace.
	b, err := c.o.Store.GetBinding(ctx, bindingID)
	if errors.Is(err, connectors.ErrNotFound) || (err == nil && principal(b.Owner) != owner) {
		return none, connectors.ErrNotFound
	}
	if err != nil {
		return none, err
	}
	var mu sync.Mutex
	var last delegations.Delivery
	text := c.voice(ctx, b, "", place.Chat).T("addon_place.test")
	queued, _, err := c.PostPlaceAddonMessage(ctx, b.ID, text, nil, "", nil, nil, place.Chat,
		func(context.Context) bool { return true }, func(v delegations.Delivery) {
			mu.Lock()
			last = v
			mu.Unlock()
			keep(v)
		})
	mu.Lock()
	defer mu.Unlock()
	if err != nil {
		c.log.Info("studio: a test message was not sent", "binding", b.ID, "error", err)
	}
	if queued && last.At.IsZero() {
		return PlaceTest{Queued: true}, nil
	}
	return PlaceTest{Delivery: last}, nil
}

// RemovePlace takes a place back from the add-on, also one whose connection is
// gone. Messages still queued for it are not sent. Removing one that is not
// granted is not an error.
func (c *Connectors) RemovePlace(ctx context.Context, owner, addonID, placeID string) error {
	store := c.o.AddonActions
	if store == nil {
		return delegations.ErrUnavailable
	}
	_, err := store.ChangePlaces(ctx, principal(owner), addonID, c.o.Clock(), func(list []delegations.Connection) ([]delegations.Connection, error) {
		for i := range list {
			list[i].Places = slices.DeleteFunc(list[i].Places, func(p delegations.GrantedPlace) bool {
				return PlaceIDOf(list[i].Binding, p.Chat) == placeID
			})
		}
		return slices.DeleteFunc(list, func(conn delegations.Connection) bool { return len(conn.Places) == 0 }), nil
	})
	return err
}
