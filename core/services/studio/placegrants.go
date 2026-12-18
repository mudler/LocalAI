// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
)

// The grants of places to add-ons. The choice of a place is the permission, so
// only a request of the signed-in person in their own browser session, or
// their own confirmation, may call these. Nothing here is a host operation of
// an add-on or a tool of an agent or a model, and none may be made of it.

// MaxGrantedPlaces bounds the places of one add-on for one person.
const MaxGrantedPlaces = 32

// PlaceChoice is the place that a person picks. It names no chat: only what
// Places lists can be granted or tested, so that a typed ID cannot reach the
// direct chat of another person.
type PlaceChoice struct {
	// PlaceID is the ID of a place that Places lists, or of one already
	// granted.
	PlaceID string
	// Answer is one of the delegations.Answer* values; empty is AnswerMe.
	Answer string
	// Receives is set when the person adds the place on the add-on's page or
	// in a chat: it then also gets the messages that name no destination. It
	// is never turned off by a later grant of the same place.
	Receives bool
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
	binding, place, granted, err := c.choosePlace(ctx, owner, addonID, d, in)
	if err != nil {
		return none, "", err
	}
	d, err = store.ChangePlaces(ctx, owner, addonID, c.o.Clock(), func(list []delegations.Connection) ([]delegations.Connection, error) {
		next := place
		total := 0
		for _, conn := range list {
			total += len(conn.Places)
		}
		i := slices.IndexFunc(list, func(conn delegations.Connection) bool { return conn.Binding == binding })
		j := -1
		if i >= 0 {
			j = slices.IndexFunc(list[i].Places, func(p delegations.GrantedPlace) bool { return p.Chat == place.Chat })
		}
		switch {
		case j >= 0:
			// The same grant goes on, as it is now: its messages stay
			// answerable.
			next = list[i].Places[j]
		case granted:
			// Removed since it was read: a change of its answer must not
			// grant it again.
			return nil, connectors.ErrNotFound
		case total >= MaxGrantedPlaces:
			return nil, fmt.Errorf("%w: at most %d places", connectors.ErrInvalid, MaxGrantedPlaces)
		}
		next.Answer, next.Receives = in.Answer, next.Receives || in.Receives
		if i < 0 {
			list, i = append(list, delegations.Connection{Binding: binding}), len(list)
		}
		if j >= 0 {
			list[i].Places[j] = next
		} else {
			list[i].Places = append(list[i].Places, next)
		}
		return list, nil
	})
	if err != nil {
		return none, "", err
	}
	return d, PlaceIDOf(binding, place.Chat), nil
}

// grantedPlace finds the grant of d that has the place ID.
func grantedPlace(d delegations.Delegation, placeID string) (string, delegations.GrantedPlace, bool) {
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			if PlaceIDOf(conn.Binding, p.Chat) == placeID {
				return conn.Binding, p, true
			}
		}
	}
	return "", delegations.GrantedPlace{}, false
}

// listedPlace is the place of owner that has the ID, as Places lists it now.
// A failure to list is an error, never a place.
func (c *Connectors) listedPlace(ctx context.Context, owner, addonID, placeID string) (Place, error) {
	places, _, err := c.Places(ctx, owner, PlaceQuery{AddonID: addonID})
	if err != nil {
		return Place{}, err
	}
	i := slices.IndexFunc(places, func(p Place) bool { return p.ID == placeID })
	if i < 0 {
		return Place{}, connectors.ErrNotFound
	}
	return places[i], nil
}

// choosePlace checks the choice against what the person owns. granted says
// that the place is one of d, which is changed without asking the platforms
// again.
func (c *Connectors) choosePlace(ctx context.Context, owner, addonID string, d delegations.Delegation, in PlaceChoice) (binding string, place delegations.GrantedPlace, granted bool, err error) {
	if binding, p, ok := grantedPlace(d, in.PlaceID); ok {
		return binding, p, true, nil
	}
	if in.PlaceID == PlaceInboxID {
		return delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace}, false, nil
	}
	p, err := c.listedPlace(ctx, owner, addonID, in.PlaceID)
	if err != nil {
		return "", place, false, err
	}
	if p.State != PlaceOK {
		return "", place, false, fmt.Errorf("%w: the place is unavailable", connectors.ErrInvalid)
	}
	return p.Binding, delegations.GrantedPlace{Chat: p.Chat, Label: p.Name}, false, nil
}

// PlaceTest is how a test message to a place went.
type PlaceTest struct {
	delegations.Delivery
	// Queued says that the message waits for the limit of the connection, so
	// its result is not known yet.
	Queued bool
}

// TestPlace sends the one test line of the host to a listed place of owner,
// which need not be granted, and says how it went. It grants nothing. For a granted
// place the result is also kept as its last delivery. The LocalAI inbox is no
// chat: it is ErrInvalid here.
//
// Like GrantPlace, only a request of the person may lead here.
func (c *Connectors) TestPlace(ctx context.Context, owner, addonID string, in PlaceChoice) (PlaceTest, error) {
	return c.sendTest(ctx, owner, addonID, in, func(v hostmsg.Voice) string { return v.T("addon_place.test") })
}

// sendTest is TestPlace with the words of the host's line.
func (c *Connectors) sendTest(ctx context.Context, owner, addonID string, in PlaceChoice, words func(hostmsg.Voice) string) (PlaceTest, error) {
	var none PlaceTest
	owner = principal(owner)
	store := c.o.AddonActions
	if store == nil {
		return none, delegations.ErrUnavailable
	}
	if in.PlaceID == PlaceInboxID {
		return none, fmt.Errorf("%w: the inbox takes no chat message", connectors.ErrInvalid)
	}
	d, _, err := store.Get(ctx, owner, addonID)
	if err != nil {
		return none, err
	}
	// Listed now, also for a granted place.
	place, err := c.listedPlace(ctx, owner, addonID, in.PlaceID)
	if err != nil {
		return none, err
	}
	// Stored while the place is granted; the store ignores any other.
	var destination string
	if binding, p, ok := grantedPlace(d, in.PlaceID); ok {
		_, destination = d.PlaceSelectors(binding, p)
	} else if place.State != PlaceOK {
		return none, fmt.Errorf("%w: the place is unavailable", connectors.ErrInvalid)
	}
	keep := func(v delegations.Delivery) {
		if destination == "" {
			return
		}
		if err := store.RecordDelivery(context.WithoutCancel(ctx), owner, addonID, destination, v); err != nil {
			c.log.Warn("studio: could not keep how a test message went", "addon", addonID, "error", err)
		}
	}
	b, err := c.o.Store.GetBinding(ctx, place.Binding)
	if err != nil {
		return none, err
	}
	var mu sync.Mutex
	var last delegations.Delivery
	text := words(c.voice(ctx, b, "", place.Chat))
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
