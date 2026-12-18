// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The delivery tool: the person reads and changes where add-ons reach them by
// asking in a chat. It reads for the owner alone and only ever proposes a
// change (see deliverychange.go). One tool with an action, because the three
// actions share one domain.
//
// The description and the schema name no add-on, place or connection, so that
// the tool list stays the same from one turn to the next, whoever writes, and
// keeps its prompt cache.

const deliveryToolName = "delivery"

const deliveryDescription = "Where add-ons reach the person with their messages (reports, updates, alerts). " +
	"list: where each add-on sends now. places: the places that can be chosen. " +
	"propose: add or remove a place for an add-on, or set who may answer there; the host asks the person to confirm and nothing changes before that. " +
	"Only the owner may use it."

const deliverySchema = `{"type":"object","properties":{` +
	`"action":{"type":"string","enum":["list","places","propose"]},` +
	`"op":{"type":"string","enum":["add","remove"],"description":"Required for propose."},` +
	`"addon":{"type":"string","description":"The add-on, by name or ID."},` +
	`"place":{"type":"string","description":"Required for propose: \"here\" for the chat this request came from, \"inbox\", a chat name such as #ops, or a place ID from places. A platform chat ID is not accepted."},` +
	`"bot":{"type":"string","description":"The connection, when two have a place of the same name."},` +
	`"answer":{"type":"string","enum":["me","verified","everyone"],"description":"Who may answer the add-on's messages there. Only when the person asks."}},` +
	`"required":["action"]}`

type deliveryArgs struct {
	Action, Op, Addon, Place, Bot, Answer string
}

func (s *Service) registerDeliveryTools() error {
	return s.builtins.Register(builtins.Tool{
		ID: deliveryToolName, Label: "Add-on delivery", Description: deliveryDescription, Unlisted: true,
		Build: func(ctx context.Context, c builtins.Chat) (session.Tool, bool, string) {
			// The proposals that already have a card in this turn.
			carded := &sync.Map{}
			addons, why := s.deliveryAddons(ctx, c)
			if len(addons) == 0 {
				return session.Tool{}, false, why
			}
			return session.Tool{Description: deliveryDescription, Schema: json.RawMessage(deliverySchema),
				Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
					return s.connectors.deliveryTool(ctx, c, carded, raw)
				}}, true, ""
		},
	})
}

// deliveryAddons lists the add-ons that the delivery tool of the chat can
// serve, or says why the chat has no such tool.
func (s *Service) deliveryAddons(ctx context.Context, c builtins.Chat) ([]MessagingAddon, string) {
	conns := s.connectors
	switch {
	case conns == nil || conns.o.MessagingAddons == nil || conns.o.AddonActions == nil || s.changes == nil || s.changes.ready() != nil:
		return nil, "add-on delivery is not available on this server"
	case c.SubAgent:
		return nil, "a sub-agent cannot change where add-ons reach the person"
	case c.Origin != "" && c.Origin != session.OriginConnector:
		return nil, "a run that started by itself cannot change where add-ons reach the person"
	}
	owner := principal(c.Actor.Principal)
	if s.d.Users != nil {
		u, err := s.d.Users(ctx, owner)
		if err != nil || (s.d.Allowed != nil && !s.d.Allowed(u, auth.FeatureConnectors)) {
			return nil, "connections are not enabled for this account"
		}
	}
	list, err := conns.o.MessagingAddons(ctx, owner)
	if err != nil {
		conns.log.Warn("studio: could not list the add-ons that send messages", "error", err)
		return nil, "the add-ons cannot be listed now"
	}
	if len(list) == 0 {
		return nil, "no add-on of this account sends messages"
	}
	list = slices.Clone(list)
	for i := range list {
		list[i].Name = hostName(list[i].Name)
	}
	return list, ""
}

// hostName is a name from a platform or a person as part of a line the host
// writes: on one line, and without the marks that separate the parts of it.
func hostName(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("·", "-", ",", " ").Replace(s)), " ")
}

// deliveryAsk is who asks in the turn that runs the tool.
type deliveryAsk struct {
	owner string
	// binding is nil for the signed-in person at the web UI.
	binding *connectors.Binding
	// chat, thread and sender are the message of a messaging app that asked.
	chat, thread, sender string
	// shared is set when other people read the chat.
	shared bool
	voice  hostmsg.Voice
}

// deliveryAsker says who asks. Only the owner passes: the signed-in person in
// a chat at the web, or in a messaging app senders who are each marked "This is
// me" now.
func (c *Connectors) deliveryAsker(ctx context.Context, chat builtins.Chat) (deliveryAsk, error) {
	a := deliveryAsk{owner: principal(chat.Actor.Principal)}
	unattendedTurn := errors.New("this turn started by itself, so where add-ons reach the person can be neither read nor changed in it")
	if c.svc.access.standingOf(chat.Actor.ChatID) != nil && chat.Origin == "" {
		return a, unattendedTurn
	}
	if chat.Origin == "" {
		return a, nil
	}
	g, ok := c.svc.access.get(chat.Actor.ChatID)
	switch {
	case !ok:
		return a, unattendedTurn
	case g.Typed:
		return a, nil // the owner of the chat typed it at the web UI
	}
	b, err := c.o.Store.GetBinding(ctx, chat.OriginID)
	if err != nil {
		return a, errors.New("the connection of this chat cannot be read now")
	}
	now := c.o.Clock()
	mine := principal(b.Owner) == a.owner && len(g.Who) > 0
	for _, w := range g.Who {
		mine = mine && b.IsMe(w.ID, now)
	}
	for _, id := range g.Senders {
		mine = mine && b.IsMe(id, now)
	}
	sender, place := "", ""
	if len(g.Who) > 0 {
		sender, place = g.Who[0].ID, g.Who[0].Chat
	}
	v := c.voice(ctx, b, sender, place)
	if !mine {
		return a, errors.New(v.T("delivery.owner_only"))
	}
	a.binding, a.sender, a.voice, a.shared = &b, sender, v, !g.Direct
	a.chat, a.thread = g.Who[0].Chat, g.Who[0].Thread
	for _, w := range g.Who[1:] {
		if w.Chat != a.chat {
			a.chat = "" // messages of two chats: "here" is none of them
		}
	}
	return a, nil
}

func (c *Connectors) deliveryTool(ctx context.Context, chat builtins.Chat, carded *sync.Map, raw json.RawMessage) (string, error) {
	var in deliveryArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("%w: %v", errToolArguments, err)
	}
	// Asked again at each call: the rights may have changed since the turn
	// began.
	ask, err := c.deliveryAsker(ctx, chat)
	if err != nil {
		return "", err
	}
	addons, why := c.svc.deliveryAddons(ctx, chat)
	if len(addons) == 0 {
		return "", errors.New(why)
	}
	// Only propose takes an op.
	if in.Action == "" && in.Op != "" {
		in.Action = "propose"
	}
	switch in.Action {
	case "":
		return "", errors.New(`missing "action": give "list", "places" or "propose"`)
	case "list":
		if ask.shared && in.Addon == "" {
			return "", errors.New("others read this chat: give addon, the one the person asks about. The whole list is for a direct message or the web")
		}
		if in.Addon != "" {
			a, err := matchAddon(addons, in.Addon)
			if err != nil {
				return "", err
			}
			addons = []MessagingAddon{a}
		}
		return c.listDelivery(ctx, ask, addons)
	case "places":
		if ask.shared {
			return "", errors.New("others read this chat, so the places are not listed here. Propose the place the person named, or ask them to write in a direct message")
		}
		return c.listDeliveryPlaces(ctx, ask)
	case "propose":
		if c.svc.access.selfStarted(chat.Actor.ChatID) {
			return "", errors.New("this turn started by itself, so no change can be proposed in it; the person can ask for it")
		}
		// Only an addition takes an answer. Nothing else says which way a
		// call without op goes, and a wrong guess would take a place away.
		if in.Op == "" && in.Answer != "" {
			in.Op = deliveryAdd
		}
		switch in.Op {
		case deliveryAdd, deliveryRemove:
		case "":
			// Said in full: a small model reads a short error as "already done".
			return "", errors.New(`missing "op": give "add" or "remove". Nothing was proposed or changed; call again with op`)
		default:
			return "", errors.New(`op must be "add" or "remove". Nothing was proposed or changed`)
		}
		a, err := matchAddon(addons, in.Addon)
		if err != nil {
			return "", err
		}
		return c.proposeDelivery(ctx, chat, ask, carded, a, in)
	}
	return "", errors.New(`action must be "list", "places" or "propose"`)
}

func matchAddon(addons []MessagingAddon, name string) (MessagingAddon, error) {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" && len(addons) == 1 {
		return addons[0], nil
	}
	var near []MessagingAddon
	for _, a := range addons {
		id, title := strings.ToLower(a.ID), strings.ToLower(a.Name)
		if want == id || want == title {
			return a, nil
		}
		if want != "" && (strings.Contains(title, want) || strings.Contains(want, title)) {
			near = append(near, a)
		}
	}
	if len(near) == 1 {
		return near[0], nil
	}
	names := make([]string, len(addons))
	for i, a := range addons {
		names[i] = a.Name
	}
	problem := "no such add-on"
	if want == "" {
		problem = `missing "addon"`
	}
	return MessagingAddon{}, fmt.Errorf("%s: say which add-on; those that send messages are: %s", problem, strings.Join(names, ", "))
}

// deliveryView is what the tool knows of the places of a person.
type deliveryView struct {
	places []Place
	bots   map[string]string
}

func (c *Connectors) deliveryView(ctx context.Context, owner, addonID string) (deliveryView, error) {
	v := deliveryView{bots: map[string]string{}}
	places, _, err := c.Places(ctx, owner, PlaceQuery{AddonID: addonID})
	if err != nil {
		return v, errors.New("the places cannot be listed now")
	}
	all, err := c.o.Store.ListBindings(ctx, owner)
	if err != nil {
		return v, errors.New("the connections cannot be listed now")
	}
	for _, b := range all {
		if principal(b.Owner) == owner {
			v.bots[b.ID] = hostName(b.Name)
		}
	}
	v.places = places
	return v, nil
}

func (v deliveryView) place(id string) (Place, bool) {
	i := slices.IndexFunc(v.places, func(p Place) bool { return p.ID == id })
	if i < 0 {
		return Place{}, false
	}
	return v.places[i], true
}

// item is a place as the person reads it. label is the name that a grant kept.
func (v deliveryView) item(binding, id, label string) deliveryItem {
	if id == PlaceInboxID {
		return deliveryItem{Type: PlaceInbox}
	}
	p, ok := v.place(id)
	out := deliveryItem{Name: hostName(label), Type: PlaceGroup, Bot: v.bots[binding]}
	if ok {
		out.Type = p.Type
		if out.Name == "" {
			out.Name = hostName(p.Name)
		}
	}
	return out
}

// words is the item as a line of text, in the voice v.
func (i deliveryItem) words(v hostmsg.Voice) string {
	if i.Type == PlaceInbox {
		return v.T("delivery.place.inbox")
	}
	name := i.Name
	switch {
	case i.Type == PlaceOwn:
		name = v.T("delivery.place.own")
	case name != "":
	case i.Type == PlaceDirect:
		name = v.T("delivery.place.direct")
	default:
		name = v.T("delivery.place.chat")
	}
	if i.Bot != "" {
		name += " · " + i.Bot
	}
	if i.Answer != "" {
		name += " (" + v.T("delivery.who."+i.Answer) + ")"
	}
	return name
}

// granted is one place of an add-on.
type granted struct {
	id, binding, answer, destination string
	// receives says that the place gets what names no destination.
	receives bool
	item     deliveryItem
}

func (v deliveryView) granted(d delegations.Delegation) []granted {
	var out []granted
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			g := granted{id: PlaceIDOf(conn.Binding, p.Chat), binding: conn.Binding, answer: p.Answer, receives: p.Receives}
			if g.answer == "" {
				g.answer = delegations.AnswerMe
			}
			_, g.destination = d.PlaceSelectors(conn.Binding, p)
			g.item = v.item(conn.Binding, g.id, p.Label)
			out = append(out, g)
		}
	}
	return out
}

func (c *Connectors) listDelivery(ctx context.Context, ask deliveryAsk, addons []MessagingAddon) (string, error) {
	view, err := c.deliveryView(ctx, ask.owner, "")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, a := range addons {
		d, _, err := c.o.AddonActions.Get(ctx, ask.owner, a.ID)
		if err != nil {
			return "", errors.New("the places of the add-ons cannot be read now")
		}
		last, err := c.o.AddonActions.Deliveries(ctx, ask.owner, a.ID)
		if err != nil {
			return "", errors.New("the deliveries cannot be read now")
		}
		fmt.Fprintf(&b, "%s:\n", a.Name)
		n := 0
		for _, g := range view.granted(d) {
			n++
			fmt.Fprintf(&b, "- %s", g.item.words(hostmsg.Voice{}))
			if g.receives {
				b.WriteString(", default place")
			} else {
				b.WriteString(", not a default place: it gets only what the add-on sends there itself, for one of its settings or items")
			}
			if g.binding != delegations.InboxPlace {
				fmt.Fprintf(&b, ", may answer: %s", g.answer)
			}
			switch v, ok := last[g.destination]; {
			case !ok:
				b.WriteString(", nothing delivered yet\n")
			case v.OK:
				fmt.Fprintf(&b, ", last delivery %s: arrived\n", v.At.UTC().Format("2006-01-02 15:04 MST"))
			default:
				fmt.Fprintf(&b, ", last delivery %s: failed (%s)\n", v.At.UTC().Format("2006-01-02 15:04 MST"), v.Reason)
			}
		}
		for _, conn := range d.Connections() {
			if name, ok := view.bots[conn.Binding]; ok {
				n++
				fmt.Fprintf(&b, "- also through %s, set on the add-on's page (not changed from a chat)\n", name)
			}
		}
		if n == 0 {
			b.WriteString("- no place chosen\n")
		}
		b.WriteString("- the add-on's own settings may send elsewhere (for one of its settings or items); they are not shown or changed here\n")
	}
	return b.String(), nil
}

func (c *Connectors) listDeliveryPlaces(ctx context.Context, ask deliveryAsk) (string, error) {
	view, err := c.deliveryView(ctx, ask.owner, "")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, p := range view.places {
		item := deliveryItem{Name: hostName(p.Name), Type: p.Type, Bot: view.bots[p.Binding]}
		fmt.Fprintf(&b, "- %s (id %s, %s)", item.words(hostmsg.Voice{}), p.ID, p.Type)
		if p.State != PlaceOK {
			fmt.Fprintf(&b, " unavailable: %s", p.Reason)
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// placeWord is a chat name as the person may type it.
func placeWord(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "#"))
}

// namedPlace picks the place that the request names among candidates. Nothing
// here reads a chat ID: a model names a place by its ID, its name, "inbox" or
// "here", and here is the chat that the message really came from.
func (c *Connectors) namedPlace(ask deliveryAsk, candidates []Place, bots map[string]string, in deliveryArgs) (Place, error) {
	want := placeWord(in.Place)
	var found []Place
	switch want {
	case "":
		return Place{}, errors.New(`missing "place": give "here", "inbox", a chat name or a place ID. Nothing was proposed or changed`)
	case "here":
		if ask.binding == nil || ask.chat == "" {
			return Place{}, errors.New("here means a chat of a messaging app; name the place instead")
		}
		id := PlaceIDOf(ask.binding.ID, ask.chat)
		found = keepPlaces(candidates, func(p Place) bool { return p.ID == id })
		if len(found) == 0 {
			return Place{}, errors.New("this chat cannot receive the add-on's messages, or is not one of its places")
		}
	case "inbox", "notifications", "localai notifications":
		found = keepPlaces(candidates, func(p Place) bool { return p.ID == PlaceInboxID })
	default:
		found = keepPlaces(candidates, func(p Place) bool { return p.ID == want })
		if len(found) == 0 {
			// A name that only strangers gave a chat names nothing.
			found = keepPlaces(candidates, func(p Place) bool {
				return !p.Unknown && p.Name != "" && (placeWord(p.Name) == want || placeWord(hostName(p.Name)) == want)
			})
		}
	}
	if in.Bot != "" {
		found = keepPlaces(found, func(p Place) bool { return strings.EqualFold(bots[p.Binding], strings.TrimSpace(in.Bot)) })
	}
	// The bot that was asked is the one that posts.
	if len(found) > 1 && ask.binding != nil {
		if here := keepPlaces(found, func(p Place) bool { return p.Binding == ask.binding.ID }); len(here) > 0 {
			found = here
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Place{}, errors.New("no such place; a platform chat ID is not accepted")
	}
	return Place{}, errors.New("more than one place matches: give bot, the name of the connection")
}

func keepPlaces(in []Place, keep func(Place) bool) []Place {
	var out []Place
	for _, p := range in {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}

func (c *Connectors) proposeDelivery(ctx context.Context, chat builtins.Chat, ask deliveryAsk, carded *sync.Map, addon MessagingAddon, in deliveryArgs) (string, error) {
	switch in.Answer {
	case "", delegations.AnswerMe, delegations.AnswerVerified, delegations.AnswerEveryone:
	default:
		return "", errors.New("answer must be me, verified or everyone")
	}
	view, err := c.deliveryView(ctx, ask.owner, addon.ID)
	if err != nil {
		return "", err
	}
	d, _, err := c.o.AddonActions.Get(ctx, ask.owner, addon.ID)
	if err != nil {
		return "", errors.New("the places of the add-on cannot be read now")
	}
	have := view.granted(d)
	find := func(id string) int { return slices.IndexFunc(have, func(g granted) bool { return g.id == id }) }
	content := deliveryContent{Op: in.Op, Addon: addon.ID, AddonName: addon.Name, Before: []deliveryItem{}, After: []deliveryItem{}}
	for _, g := range have {
		content.Before = append(content.Before, g.item)
	}
	binding := ""
	switch in.Op {
	case deliveryAdd:
		p, err := c.namedPlace(ask, view.places, view.bots, in)
		if err != nil {
			return "", err
		}
		i := find(p.ID)
		if i < 0 && p.State != PlaceOK {
			return "", fmt.Errorf("that place is unavailable (%s); it can be fixed on the add-on's page", p.Reason)
		}
		binding, content.Place, content.Item = p.Binding, p.ID, view.item(p.Binding, p.ID, "")
		if p.ID == PlaceInboxID {
			binding = delegations.InboxPlace
		}
		content.Answer = in.Answer
		if content.Answer == "" {
			content.Answer = delegations.AnswerMe
			if i >= 0 {
				content.Answer = have[i].answer
			}
		}
		content.After = slices.Clone(content.Before)
		switch {
		case i < 0:
			content.After = append(content.After, content.Item)
		case have[i].answer != content.Answer:
			content.OldAnswer = have[i].answer
			content.Before[i].Answer, content.After[i].Answer = content.OldAnswer, content.Answer
		// The same place that the add-on asked for, added by the person now:
		// it starts to receive.
		case have[i].receives:
			return "", errors.New("nothing changes: the add-on already sends there")
		}
	case deliveryRemove:
		// Only what is granted can be removed, listed or not.
		var mine []Place
		for _, g := range have {
			p, ok := view.place(g.id)
			if !ok {
				p = Place{ID: g.id, Binding: g.binding, Type: g.item.Type}
			}
			p.Name, p.Unknown = g.item.Name, false
			mine = append(mine, p)
		}
		p, err := c.namedPlace(ask, mine, view.bots, in)
		if err != nil {
			return "", err
		}
		i := find(p.ID)
		content.Place, content.Item = p.ID, have[i].item
		for j, g := range have {
			if j != i {
				content.After = append(content.After, g.item)
			}
		}
		// What the removal does not stop: the default connections.
		for _, conn := range d.Connections() {
			if name := view.bots[conn.Binding]; conn.Automatic() && name != "" {
				content.Defaults = append(content.Defaults, name)
			}
		}
	}
	if content.State, err = c.deliveryState(ctx, ask.owner, addon.ID, binding, content.Place); err != nil {
		return "", errors.New("the change cannot be prepared now")
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	src := contract.ChangeSource{Chat: chat.Actor.ChatID}
	if ask.binding != nil {
		src = sourceOf(chat)
		src.Sender = ask.sender
	}
	place, english := content.Item.words(hostmsg.Voice{}), hostmsg.Voice{}
	summary := fmt.Sprintf("Send %s messages to %s", addon.Name, place)
	switch {
	case content.Op == deliveryRemove:
		summary = fmt.Sprintf("Stop sending %s messages to %s", addon.Name, place)
	case content.OldAnswer != "":
		summary = fmt.Sprintf("Change who may answer %s in %s from %s to %s", addon.Name, place,
			english.T("delivery.who."+content.OldAnswer), english.T("delivery.who."+content.Answer))
	}
	p, repeat, err := c.svc.changes.proposeOnce(ctx, ProposeInput{User: ask.owner, Agent: chat.AgentID, Source: src,
		Kind: string(contract.ChangeDelivery), Scope: string(contract.ScopeUser), Target: addon.ID, Content: string(raw), Summary: summary})
	if err != nil {
		return "", changeErr(err)
	}
	// A model may make the same call twice: one card for each answer.
	if _, shown := carded.LoadOrStore(p.ID, true); !shown {
		session.SetToolCard(ctx, session.ToolCard{Kind: ChangeProposalCardKind, ID: p.ID})
	}
	again := fmt.Sprintf("Already proposed: %s. It waits for the person's confirmation, and no second proposal was made. Nothing changes yet. Do not say it is done.", p.Summary)
	if repeat && ask.binding == nil {
		return again, nil
	}
	// The ID stays out of what the model reads: with authentication off, a
	// program that knows it could send the confirmation of the web page.
	head := fmt.Sprintf("Proposal stored: %s. Nothing changes yet, and it expires in 24 hours. Do not say it is done.", p.Summary)
	if content.Op == deliveryRemove {
		head += " Tell the person: " + content.stillSends(hostmsg.Voice{}, ask.shared)
	}
	if ask.binding == nil {
		return head + " The person confirms on the card in this chat.", nil
	}
	// A messaging app has no card to look back at, so a repeated request
	// writes the confirmation again.
	queued, err := c.postDeliveryAsk(ctx, ask, p, content)
	if repeat {
		head = again
	}
	switch {
	case err != nil:
		c.log.Warn("studio: could not write a delivery confirmation to its chat", "proposal", p.ID, "error", err)
		return head + " The host could not write the confirmation in this chat, so it waits in the web interface.", nil
	case queued:
		return head + " The host writes the confirmation in this chat shortly; the person answers there.", nil
	}
	return head + " The host wrote the confirmation in this chat; the person answers there. Say in one short sentence that you asked.", nil
}
