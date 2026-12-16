package studio

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The buttons of the reminder of a thing that an add-on reported (see
// reminders.ActionID), and the word that stands for one where the app shows no
// buttons. The host answers with no model, and no answer repeats anything of
// the thing: the person may have lost it since the reminder was sent.
const (
	thingActionPrefix = "thing:"
	thingVerbLater    = "1h"
	thingVerbOK       = "ok"
	// thingPurpose is the purpose of the add-on contract that a connection
	// carries to get reminders.
	thingPurpose = "reminders"
)

// answerThing answers a tap on a button of such a reminder, or the word "1h"
// in the chat that got one. It reports false for any other message.
func (c *Connectors) answerThing(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, v hostmsg.Voice) (reply string, handled bool) {
	store := c.o.Reminders
	if rest, ok := strings.CutPrefix(m.Action, thingActionPrefix); ok {
		token, verb, _ := strings.Cut(rest, ":")
		if store == nil || (verb != thingVerbLater && verb != thingVerbOK) {
			return v.T("reminder.gone"), true
		}
		mark, found, err := store.MarkByToken(ctx, token)
		if err != nil {
			return c.thingFailed(b, v, err), true
		}
		if !found || mark.User != b.Owner {
			return v.T("reminder.gone"), true
		}
		return c.answerMark(ctx, b, m.Chat, mark, verb, v), true
	}
	if store == nil || m.Action != "" || strings.ToLower(strings.Trim(strings.TrimSpace(m.Text), ".!")) != thingVerbLater {
		return "", false
	}
	// A kind with buttons takes taps only: a reply there is for the agent.
	if k := c.kindOf(ctx, b); k != nil && k.Actions {
		return "", false
	}
	mark, ok := c.lastThingMark(ctx, b, m.Chat)
	if !ok {
		return "", false
	}
	return c.answerMark(ctx, b, m.Chat, mark, thingVerbLater, v), true
}

// takesThings reports whether chat is where b now gets the reminders of an
// add-on for its owner. A mark names no connection, so this is what ties a
// button to one.
func (c *Connectors) takesThings(ctx context.Context, b connectors.Binding, chat, addon string) bool {
	if c.o.AddonActions == nil {
		return false
	}
	d, ok, err := c.o.AddonActions.Get(ctx, b.Owner, addon)
	if err != nil {
		c.log.Warn("studio: could not read the delegation of a reminder", "binding", b.ID, "addon", addon, "error", err)
		return false
	}
	return ok && slices.ContainsFunc(d.ForReminders().Connections(), func(cn delegations.Connection) bool {
		return cn.Binding == b.ID && cn.Carries(thingPurpose)
	}) && c.notifyTarget(ctx, b).Chat == chat
}

// lastThingMark is the mark of the newest message with buttons that b got for
// its owner within replyWindow, of an add-on whose reminders this chat gets.
func (c *Connectors) lastThingMark(ctx context.Context, b connectors.Binding, chat string) (best reminders.Mark, found bool) {
	settings, err := c.o.Reminders.Settings(ctx)
	if err != nil {
		c.log.Warn("studio: could not read the reminder settings", "binding", b.ID, "error", err)
		return best, false
	}
	now := c.o.Clock()
	takes := map[string]bool{}
	for _, s := range settings {
		// Reminders that are off take no reply, however new their message is.
		if s.User != b.Owner || !s.Saved {
			continue
		}
		ok, asked := takes[s.Addon]
		if !asked {
			ok = c.takesThings(ctx, b, chat, s.Addon)
			takes[s.Addon] = ok
		}
		if !ok {
			continue
		}
		marks, err := c.o.Reminders.Marks(ctx, s.User, s.Addon, s.Resource)
		if err != nil {
			c.log.Warn("studio: could not read the reminders of a chat", "binding", b.ID, "error", err)
			continue
		}
		for _, mark := range marks {
			// Most marks stand for no such message: grouped, summarised,
			// missed or inbox-only reminders offered no reply word.
			if !slices.Contains(mark.Told, b.ID) || now.Sub(mark.ToldAt) > replyWindow {
				continue
			}
			if !found || mark.ToldAt.After(best.ToldAt) {
				best, found = mark, true
			}
		}
	}
	return best, found
}

// answerMark applies a button to the mark of the owner of b. The reply is in
// the language of the person's setting, as the reminder was.
func (c *Connectors) answerMark(ctx context.Context, b connectors.Binding, chat string, mark reminders.Mark, verb string, v hostmsg.Voice) string {
	store := c.o.Reminders
	if !c.takesThings(ctx, b, chat, mark.Addon) {
		return v.T("reminder.gone")
	}
	setting, ok, err := store.Setting(ctx, mark.User, mark.Addon, mark.Resource)
	if err != nil {
		return c.thingFailed(b, v, err)
	}
	if !ok || !setting.Saved {
		return v.T("reminder.gone")
	}
	v = hostmsg.In(setting.Language)
	if c.o.Access != nil && b.Owner != AnonymousPrincipal {
		if err := c.o.Access(ctx, b.Owner, mark.Addon); err != nil {
			return v.T("reminder.gone")
		}
	}
	if verb == thingVerbOK {
		return v.T("reminder.noted")
	}
	thing, ok, err := store.Thing(ctx, mark.ThingID)
	if err != nil {
		return c.thingFailed(b, v, err)
	}
	if !ok {
		return v.T("reminder.gone") // marks can outlive their thing
	}
	things, err := store.Things(ctx, mark.Addon, mark.Resource)
	if err != nil {
		return c.thingFailed(b, v, err)
	}
	at := c.o.Clock().Add(time.Hour)
	if err := store.SetAgain(ctx, mark.Token, at); err != nil {
		return c.thingFailed(b, v, err)
	}
	return v.T("reminder.snoozed", "when", at.In(reminders.ZoneOf(setting, thing, things)).Format("15:04"))
}

// thingFailed answers when the records could not be read or written.
func (c *Connectors) thingFailed(b connectors.Binding, v hostmsg.Voice, err error) string {
	c.log.Warn("studio: could not answer a reminder", "binding", b.ID, "error", err)
	return v.T("unavailable")
}
