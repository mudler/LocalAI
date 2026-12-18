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
	"unicode"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/resourcesets"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A place is where a message of LocalAI can reach a person: a chat of one of
// their connections, or their LocalAI inbox. A place grants nothing by itself,
// and nothing here names an add-on or a platform.

// The types of a place.
const (
	// PlaceChannel is a channel that is listed on the connection or that the
	// platform reports.
	PlaceChannel = "channel"
	// PlaceGroup is a chat that is not known to be one-to-one: a group or a
	// channel where the bot received a message.
	PlaceGroup = "group"
	// PlaceOwn is the person's own chat with the bot.
	PlaceOwn = "own"
	// PlaceDirect is a one-to-one chat that is not marked as the person's own:
	// only the notification chat they chose can be one.
	PlaceDirect = "direct"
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
	// not the name of the connection. A name that comes from a chat where no
	// accepted sender wrote is in quotation marks.
	Name string
	// Type is one of the Place* types, State PlaceOK or PlaceUnavailable.
	Type, State string
	// Reason is a Destination* code when State is PlaceUnavailable.
	Reason string
	// Suggested marks at most one place of a list.
	Suggested bool
	// Unverified says that people who are not verified can read the place.
	Unverified bool
	// Unknown says that only the log knows the chat and no sender that the
	// connection accepts wrote there. It is never suggested.
	Unknown bool
}

// PlaceIssue says why a connection does not show every chat it could.
type PlaceIssue struct {
	// Binding is host data.
	Binding string
	// Reason is DestinationMissingScope or DestinationPartialList.
	Reason string
	// Scope names the permission of the platform to add, or is empty when
	// the platform did not say in a form that is safe to show.
	Scope string
}

// PlaceQuery says what the places are wanted for. It only changes which place
// is suggested.
type PlaceQuery struct {
	AddonID, ResourceID string
	Purposes            []string
	// Refresh asks the platforms for their channels again instead of using a
	// recent answer.
	Refresh bool
}

// foundChat is a chat of a connection, as one source knows it.
type foundChat struct {
	chat, name, kind string
	// stranger is a chat that only strangers are known to have written in.
	stranger bool
	// platform is a channel that the platform reports. It says nothing of
	// who writes there.
	platform bool
}

const maxPlaceNameRunes = 80

// chatName is the name of a chat as the platform sent it, made safe to show:
// no line break or direction mark, a bounded length and, for a chat of
// strangers, quotation marks so that it cannot read as a label of LocalAI.
func chatName(name string, stranger bool) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || (stranger && (r == '\u201c' || r == '\u201d')) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > maxPlaceNameRunes {
		name = string(runes[:maxPlaceNameRunes])
	}
	if name != "" && stranger {
		name = "\u201c" + name + "\u201d"
	}
	return name
}

// Places lists where messages can reach owner: the chats of their own
// connections that carry messages, ordered by connection name, then the inbox.
// The direct chat of another person is never listed, unless the owner chose it
// as the notification chat. The channels that a platform reports are asked
// for at once, with a bound time; a platform that does not answer only leaves
// its channels out. The issues say what the owner can do about that.
func (c *Connectors) Places(ctx context.Context, owner string, q PlaceQuery) ([]Place, []PlaceIssue, error) {
	owner = principal(owner)
	all, err := c.o.Store.ListBindings(ctx, owner)
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(all, func(a, b connectors.Binding) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	agentRank, err := c.placeAgents(ctx, owner, q)
	if err != nil {
		return nil, nil, err
	}
	// The connections that carry messages, and why one cannot now.
	var carry []connectors.Binding
	var reasons []string
	var ask []connectors.Binding
	for _, b := range all {
		if principal(b.Owner) != owner {
			continue
		}
		kind, err := c.servingKind(ctx, b)
		if err != nil {
			return nil, nil, err
		}
		// A service that agents use as a tool, or a connection with no agent,
		// carries no message.
		if b.CredentialsOnly() || (kind != nil && !kindCanReceive(kind)) {
			continue
		}
		reason, err := c.placeReason(ctx, b, kind)
		if err != nil {
			return nil, nil, err
		}
		carry, reasons = append(carry, b), append(reasons, reason)
		if reason == "" {
			ask = append(ask, b)
		}
	}
	listed := c.platformPlaces(ctx, ask, q.Refresh)
	var out []Place
	var issues []PlaceIssue
	best, bestRank := -1, 0
	for n, b := range carry {
		reason := reasons[n]
		if l := listed[b.ID]; l.missingScope {
			issues = append(issues, PlaceIssue{Binding: b.ID, Reason: DestinationMissingScope, Scope: l.scope})
		}
		if listed[b.ID].partial {
			issues = append(issues, PlaceIssue{Binding: b.ID, Reason: DestinationPartialList})
		}
		senders, err := c.o.Store.Senders(ctx, b.ID, 0)
		if err != nil {
			return nil, nil, err
		}
		known, err := c.o.Store.KnownChats(ctx, b.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range c.placesOf(b, senders, known, listed[b.ID].chats) {
			p.State = PlaceOK
			if reason != "" {
				p.State, p.Reason = PlaceUnavailable, reason
			}
			// A chat only seen in the log or only reported by the platform may
			// be one of strangers: it is never suggested.
			chosen := p.Chat == b.NotifyChat
			_, onConnection := b.FindChannel(p.Chat)
			if rank := agentRank(b.AgentID); rank > 0 && p.State == PlaceOK && !p.Unknown && (chosen || onConnection || p.Type == PlaceOwn || p.Type == PlaceDirect) {
				rank *= 4
				switch {
				case chosen:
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
	return append(out, Place{ID: PlaceInboxID, Type: PlaceInbox, Name: "LocalAI notifications", State: PlaceOK}), issues, nil
}

// placeReason says why no chat of b can take a message now, or "".
func (c *Connectors) placeReason(ctx context.Context, b connectors.Binding, kind *contract.ConnectorKind) (string, error) {
	err := c.addonAllowed(ctx, b.Owner, b.AddonID)
	if errors.Is(err, connectors.ErrForbidden) {
		return DestinationAddonOff, nil
	}
	if err != nil {
		return "", err
	}
	switch {
	case kind == nil:
		return DestinationAddonOff, nil
	case !b.Enabled:
		return DestinationOff, nil
	}
	return "", nil
}

// placesOf lists the chats of one connection, one place each, ordered by type,
// name and chat.
func (c *Connectors) placesOf(b connectors.Binding, senders []connectors.Sender, known []connectors.KnownChat, listed []contract.ConnectorPlace) []Place {
	now := c.o.Clock()
	// direct are the chats known to be one-to-one; verified those of a
	// pairing that has not ended, mine those the owner marked as their own.
	direct, directOf := directChats(b, senders)
	verified, mine := map[string]bool{}, map[string]bool{}
	for _, p := range b.Paired {
		chat := cmp.Or(p.Chat, directOf[p.SenderID])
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
		found = append(found, foundChat{chat: ch.ID, name: name, kind: PlaceChannel})
	}
	for _, p := range b.Paired {
		if chat := cmp.Or(p.Chat, directOf[p.SenderID]); mine[chat] {
			found = append(found, foundChat{chat: chat, kind: PlaceOwn})
		}
	}
	// Only the chat that the owner chose: one that the host would guess for
	// the notices (Binding.EffectiveNotify) may be another person's.
	if b.NotifyChat != "" {
		found = append(found, foundChat{chat: b.NotifyChat, kind: PlaceGroup})
	}
	for _, k := range known {
		found = append(found, foundChat{chat: k.Chat, name: chatName(k.Name, !k.Accepted), kind: PlaceGroup, stranger: !k.Accepted})
	}
	for _, s := range senders {
		// An entry from before the registry of chats: its last chat counts
		// only with a sign that it is not one-to-one, as old entries did not say.
		if s.Chat != "" && (s.Reason == connectors.ReasonNotAddressed || s.ChatName != "" || (s.DirectChat != "" && s.DirectChat != s.Chat)) {
			stranger := !s.Allowed && !letsIn(b, s.ID, "", s.Chat, false)
			found = append(found, foundChat{chat: s.Chat, name: chatName(s.ChatName, stranger), kind: PlaceGroup, stranger: stranger})
		}
	}
	for _, l := range listed {
		found = append(found, foundChat{chat: l.ID, name: l.Name, kind: PlaceChannel, platform: true})
	}

	rank := map[string]int{PlaceOwn: 0, PlaceDirect: 1, PlaceChannel: 2, PlaceGroup: 3}
	var out []Place
	at := map[string]int{}
	for _, f := range found {
		// The notification chat is the owner's own choice; any other
		// one-to-one chat that is not theirs belongs to someone else.
		if f.chat == "" || (direct[f.chat] && !mine[f.chat] && f.chat != b.NotifyChat) {
			continue
		}
		switch {
		case mine[f.chat]:
			f.kind = PlaceOwn
		case direct[f.chat]:
			f.kind = PlaceDirect
		}
		i, ok := at[f.chat]
		if f.platform {
			// A channel is not accepted because the platform lists it: one
			// where only strangers wrote stays so, and its name is quoted.
			f.name = chatName(f.name, ok && out[i].Unknown)
		}
		if !ok {
			at[f.chat] = len(out)
			out = append(out, Place{ID: placeID(b.ID, f.chat), Binding: b.ID, Chat: f.chat, Name: f.name, Type: f.kind,
				Unverified: !verified[f.chat], Unknown: f.stranger})
			continue
		}
		out[i].Name = cmp.Or(out[i].Name, f.name)
		out[i].Unknown = out[i].Unknown && (f.stranger || f.platform)
		if rank[f.kind] < rank[out[i].Type] {
			out[i].Type = f.kind
		}
	}
	// A channel reads the same wherever its name came from: the person may
	// have typed the mark, and a platform leaves it out. A quoted name of
	// strangers stays as it is.
	for i := range out {
		if n := out[i].Name; out[i].Type == PlaceChannel && n != "" && !strings.HasPrefix(n, "#") && !strings.HasPrefix(n, "\u201c") {
			marked := []rune("#" + n)
			out[i].Name = string(marked[:min(len(marked), maxPlaceNameRunes)])
		}
	}
	slices.SortFunc(out, func(x, y Place) int {
		return cmp.Or(cmp.Compare(rank[x.Type], rank[y.Type]), strings.Compare(x.Name, y.Name), strings.Compare(x.Chat, y.Chat))
	})
	return out
}

// directChats are the chats that the senders and pairings of b show to be
// one-to-one, and the direct chat of each sender.
func directChats(b connectors.Binding, senders []connectors.Sender) (direct map[string]bool, directOf map[string]string) {
	direct, directOf = map[string]bool{}, map[string]string{}
	for _, s := range senders {
		directOf[s.ID] = s.DirectChat
		direct[s.DirectChat] = true
		// A platform whose private chat has the ID of the person.
		direct[s.ID] = true
	}
	for _, p := range b.Paired {
		direct[cmp.Or(p.Chat, directOf[p.SenderID])] = true
	}
	return direct, directOf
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
