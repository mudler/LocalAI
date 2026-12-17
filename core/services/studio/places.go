// SPDX-License-Identifier: MIT
package studio

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/resourcesets"
)

// A place is where a message of LocalAI can reach a person: a chat of one of
// their connections, or their LocalAI inbox. A place grants nothing by itself,
// and nothing here names an add-on or a platform.

// The types of a place.
const (
	// PlaceChannel is a channel listed on the connection.
	PlaceChannel = "channel"
	// PlaceGroup is a chat that is not known to be one-to-one: a group or a
	// channel where the bot received a message.
	PlaceGroup = "group"
	// PlaceOwn is the person's own chat with the bot.
	PlaceOwn = "own"
	// PlaceInbox is the LocalAI inbox.
	PlaceInbox = "inbox"
)

// The states of a place.
const (
	PlaceOK          = "ok"
	PlaceUnavailable = "unavailable"
)

// PlaceInboxID is the reserved ID of the LocalAI inbox.
const PlaceInboxID = "inbox"

// Place is one place of a person.
type Place struct {
	// ID is stable for a connection and a chat and does not show the chat.
	ID string
	// Binding and Chat are host data: an add-on or a model never gets them.
	// Both are empty for the inbox.
	Binding, Chat string
	// Name is the name of the chat, or empty when the host knows none. It is
	// not the name of the connection.
	Name string
	// Type is one of the Place* types, State PlaceOK or PlaceUnavailable.
	Type, State string
	// Reason is a Destination* code when State is PlaceUnavailable.
	Reason string
	// Suggested marks at most one place of a list.
	Suggested bool
	// Unverified says that people who are not verified can read the place.
	Unverified bool
}

// PlaceQuery says what the places are wanted for. It only changes which place
// is suggested.
type PlaceQuery struct {
	AddonID, ResourceID string
	Purposes            []string
}

// foundChat is a chat of a connection, as one source knows it.
type foundChat struct {
	chat, name, kind string
}

// platformChats is where the chats that the platform itself reports join the
// list. No connector reports any yet.
func (c *Connectors) platformChats(context.Context, connectors.Binding) []foundChat {
	return nil
}

// Places lists where messages can reach owner: the chats of their own
// connections, ordered by connection name, then the inbox. The direct chat of
// another person is never listed.
func (c *Connectors) Places(ctx context.Context, owner string, q PlaceQuery) ([]Place, error) {
	owner = principal(owner)
	all, err := c.o.Store.ListBindings(ctx, owner)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all, func(a, b connectors.Binding) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	agentRank, err := c.placeAgents(ctx, owner, q)
	if err != nil {
		return nil, err
	}
	var out []Place
	best, bestRank := -1, 0
	for _, b := range all {
		if principal(b.Owner) != owner {
			continue
		}
		reason, err := c.placeReason(ctx, b)
		if err != nil {
			return nil, err
		}
		senders, err := c.o.Store.Senders(ctx, b.ID, 0)
		if err != nil {
			return nil, err
		}
		notify := b.EffectiveNotify(senders, c.o.Clock()).Chat
		for _, p := range c.placesOf(ctx, b, senders, notify) {
			p.State = PlaceOK
			if reason != "" {
				p.State, p.Reason = PlaceUnavailable, reason
			}
			// A chat only seen in the log may be one of strangers: it is
			// never suggested.
			if rank := agentRank(b.AgentID); rank > 0 && p.State == PlaceOK && (p.Chat == notify || p.Type != PlaceGroup) {
				rank *= 4
				switch {
				case p.Chat == notify:
					rank += 2
				case p.Type == PlaceOwn:
					rank++
				}
				if rank > bestRank {
					best, bestRank = len(out), rank
				}
			}
			out = append(out, p)
		}
	}
	if best >= 0 {
		out[best].Suggested = true
	}
	return append(out, Place{ID: PlaceInboxID, Type: PlaceInbox, Name: "LocalAI notifications", State: PlaceOK}), nil
}

// placeReason says why no chat of b can take a message now, or "".
func (c *Connectors) placeReason(ctx context.Context, b connectors.Binding) (string, error) {
	err := c.addonAllowed(ctx, b.Owner, b.AddonID)
	if errors.Is(err, connectors.ErrForbidden) {
		return DestinationAddonOff, nil
	}
	if err != nil {
		return "", err
	}
	switch k := c.kindOf(ctx, b); {
	case k == nil:
		return DestinationAddonOff, nil
	case !kindCanReceive(k) || b.CredentialsOnly():
		return DestinationToolOnly, nil
	case !b.Enabled:
		return DestinationOff, nil
	}
	return "", nil
}

// placesOf lists the chats of one connection, one place each, ordered by type,
// name and chat.
func (c *Connectors) placesOf(ctx context.Context, b connectors.Binding, senders []connectors.Sender, notify string) []Place {
	now := c.o.Clock()
	// direct are the chats known to be one-to-one; verified those of a
	// pairing that has not ended, mine those the owner marked as their own.
	direct, verified, mine := map[string]bool{}, map[string]bool{}, map[string]bool{}
	directOf := map[string]string{}
	for _, s := range senders {
		directOf[s.ID] = s.DirectChat
		direct[s.DirectChat] = true
		// A platform whose private chat has the ID of the person.
		direct[s.ID] = true
	}
	for _, p := range b.Paired {
		chat := cmp.Or(p.Chat, directOf[p.SenderID])
		direct[chat] = true
		if b.IsPaired(p.SenderID, now) {
			verified[chat] = true
		}
		if b.IsMe(p.SenderID, now) {
			mine[chat] = true
		}
	}

	var found []foundChat
	for _, ch := range b.Channels {
		name := ch.Label
		if name == ch.ID {
			name = ""
		}
		found = append(found, foundChat{ch.ID, name, PlaceChannel})
	}
	for _, p := range b.Paired {
		if chat := cmp.Or(p.Chat, directOf[p.SenderID]); mine[chat] {
			found = append(found, foundChat{chat: chat, kind: PlaceOwn})
		}
	}
	if notify != "" {
		kind := PlaceGroup
		if direct[notify] {
			kind = PlaceOwn
		}
		found = append(found, foundChat{chat: notify, kind: kind})
	}
	for _, s := range senders {
		if s.SharedChat != "" {
			found = append(found, foundChat{s.SharedChat, s.SharedName, PlaceGroup})
		}
		// An entry from before SharedChat: its last chat counts only with a
		// sign that it is not one-to-one, as old entries did not say.
		if s.Chat != "" && (s.Reason == connectors.ReasonNotAddressed || s.ChatName != "" || (s.DirectChat != "" && s.DirectChat != s.Chat)) {
			found = append(found, foundChat{s.Chat, s.ChatName, PlaceGroup})
		}
	}
	found = append(found, c.platformChats(ctx, b)...)

	rank := map[string]int{PlaceOwn: 0, PlaceChannel: 1, PlaceGroup: 2}
	var out []Place
	at := map[string]int{}
	for _, f := range found {
		// The notification chat is the owner's own choice; any other
		// one-to-one chat that is not theirs belongs to someone else.
		if f.chat == "" || (direct[f.chat] && !mine[f.chat] && f.chat != notify) {
			continue
		}
		if f.kind == PlaceChannel && mine[f.chat] {
			f.kind = PlaceOwn
		}
		i, ok := at[f.chat]
		if !ok {
			at[f.chat] = len(out)
			out = append(out, Place{ID: placeID(b.ID, f.chat), Binding: b.ID, Chat: f.chat, Name: f.name, Type: f.kind,
				Unverified: !verified[f.chat]})
			continue
		}
		out[i].Name = cmp.Or(out[i].Name, f.name)
		if rank[f.kind] < rank[out[i].Type] {
			out[i].Type = f.kind
		}
	}
	slices.SortFunc(out, func(x, y Place) int {
		return cmp.Or(cmp.Compare(rank[x.Type], rank[y.Type]), strings.Compare(x.Name, y.Name), strings.Compare(x.Chat, y.Chat))
	})
	return out
}

func placeID(binding, chat string) string {
	sum := sha256.Sum256([]byte("place\x00" + binding + "\x00" + chat))
	return hex.EncodeToString(sum[:16])
}

// placeAgents ranks the agents for the suggestion: 0 for one that does not
// work for the add-on of q or may not use its resource, 1 for one that may,
// and 2 for one whose own list names the resource.
func (c *Connectors) placeAgents(ctx context.Context, owner string, q PlaceQuery) (func(agentID string) int, error) {
	none := func(string) int { return 0 }
	if q.AddonID == "" || c.o.AddonActions == nil {
		return none, nil
	}
	d, ok, err := c.o.AddonActions.Get(ctx, owner, q.AddonID)
	if err != nil || !ok {
		return none, err
	}
	rank := map[string]int{}
	for _, a := range d.Agents() {
		ag, err := c.svc.Agent(ctx, owner, a.Agent)
		if err != nil {
			continue // a deleted agent works for nothing
		}
		if q.ResourceID == "" {
			rank[a.Agent] = 1
			continue
		}
		lim, err := c.svc.AgentLimitFor(ctx, owner, a.Agent, q.AddonID)
		switch {
		case err != nil:
			// Only the suggestion is lost: an unread limit is not leave.
			c.log.Warn("studio: could not read the limit of an agent for a suggestion", "addon", q.AddonID, "error", err)
		case lim == nil:
			rank[a.Agent] = 1
		case lim.Allows(q.ResourceID, false):
			rank[a.Agent] = 1
			if slices.ContainsFunc(ag.Resources[q.AddonID], func(e resourcesets.Entry) bool { return e.ID == q.ResourceID }) {
				rank[a.Agent] = 2
			}
		}
	}
	return func(agentID string) int { return rank[agentID] }, nil
}
