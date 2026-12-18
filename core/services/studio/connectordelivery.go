// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The confirmation of a delivery change in a messaging app: the host writes it
// with two buttons and the reply words, and only a sender marked "This is me"
// answers it.

const deliveryActionPrefix = "dlv:"

// postDeliveryAsk writes the confirmation where the request was written.
// The confirmation can be answered in this chat only once it was sent there:
// a person cannot agree to what they were never shown.
func (c *Connectors) postDeliveryAsk(ctx context.Context, ask deliveryAsk, p contract.ChangeProposal, content deliveryContent) (queued bool, err error) {
	v := ask.voice
	place := content.Item.words(v)
	if content.Item.Type != PlaceInbox && content.Place == PlaceIDOf(ask.binding.ID, ask.chat) {
		place = v.T("delivery.place.here")
	}
	key := "delivery.add"
	if content.Op == deliveryRemove {
		key = "delivery.remove"
	}
	title := v.T(key, "addon", content.AddonName, "place", place)
	if content.OldAnswer != "" {
		title = v.T("delivery.change", "addon", content.AddonName, "place", place,
			"old", v.T("delivery.who."+content.OldAnswer), "new", v.T("delivery.who."+content.Answer))
	}
	lines := []string{title}
	list := func(items []deliveryItem) string {
		if len(items) == 0 {
			return v.T("delivery.nowhere")
		}
		out := make([]string, len(items))
		for i, item := range items {
			out[i] = item.words(v)
		}
		return strings.Join(out, ", ")
	}
	if ask.shared {
		// Others read this chat: it names nothing but what was asked.
		lines = append(lines, v.T("delivery.others"))
	} else {
		lines = append(lines, v.T("delivery.old_new", "old", list(content.Before), "new", list(content.After)))
	}
	if content.Op == deliveryAdd && content.Item.Type != PlaceInbox {
		if content.Item.Type != PlaceOwn {
			lines = append(lines, v.T("delivery.readers"))
		}
		if content.OldAnswer == "" {
			lines = append(lines, v.T("delivery.any", "addon", content.AddonName))
		}
		lines = append(lines, v.T("delivery.answer."+content.Answer))
	}
	if content.Op == deliveryRemove {
		lines = append(lines, content.stillSends(v, ask.shared))
	}
	code := ChangeCode(p.ID)
	lines = append(lines, v.T("delivery.ask", "code", code))
	text := neutralMentions.ReplaceAllString(strings.Join(lines, "\n"), "${1}\u200b${2}")
	chat, thread, kept := ask.chat, ask.thread, context.WithoutCancel(ctx)
	return c.Post(ctx, Post{Binding: ask.binding.ID, Chat: ask.chat, Thread: ask.thread, Text: text,
		// The chat is the one the owner just wrote in, listed or not.
		place: true, check: func(context.Context) bool { return true },
		Delivered: func(string) { c.rememberPrompt(kept, ask.binding.ID, p.ID, chat, thread) },
		Actions: []contract.MessageAction{
			{ID: deliveryActionPrefix + "yes:" + code, Label: v.T("delivery.confirm")},
			{ID: deliveryActionPrefix + "no:" + code, Label: v.T("delivery.cancel")},
		}})
}

// tapDelivery answers a button of a delivery confirmation.
func (c *Connectors) tapDelivery(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, v hostmsg.Voice) string {
	verb, code, _ := strings.Cut(strings.TrimPrefix(m.Action, deliveryActionPrefix), ":")
	here := c.hereChanges(ctx, b, m)
	i := slices.IndexFunc(here, func(p contract.ChangeProposal) bool {
		return p.Kind == contract.ChangeDelivery && ChangeCode(p.ID) == code
	})
	if !b.IsMe(m.SenderID, c.o.Clock()) {
		if i >= 0 {
			c.svc.changes.audit(ctx, proposals.ActionRefuse, here[i], 0, "not the owner; "+byTextFrom(m.SenderID))
		}
		return v.T("delivery.owner_only")
	}
	if i < 0 || here[i].Status != contract.ProposalPending || !c.o.Clock().Before(here[i].Expires) {
		return v.T("proposal.gone")
	}
	switch verb {
	case "yes":
		verb = "confirm"
	case "no":
		verb = "cancel"
	default:
		return v.T("proposal.gone")
	}
	reply, _ := c.answerChange(ctx, b, m, here[i], verb, false, v)
	return reply
}

// confirmDelivery confirms a delivery change for the owner, who the caller
// has checked. The reply is empty when the line of the host to the new place
// already says it in this chat.
func (c *Connectors) confirmDelivery(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, p contract.ChangeProposal, v hostmsg.Voice) string {
	ctx, done := withDeliveryResult(ctx)
	if _, err := c.svc.changes.Confirm(ctx, b.Owner, p.ID); err != nil {
		c.svc.changes.audit(ctx, proposals.ActionRefuse, p, 0, "confirm failed; "+byTextFrom(m.SenderID))
		if errors.Is(err, ErrTargetChanged) {
			return v.T("delivery.stale")
		}
		return v.T("proposal.failed", "error", changeErr(err))
	}
	switch {
	case done.Failed:
		return v.T("delivery.test_failed")
	case done.Place != "" && done.Place == PlaceIDOf(b.ID, m.Chat):
		return ""
	}
	if content, err := parseDeliveryContent(p.Content); err == nil && content.Op == deliveryRemove {
		return v.T("delivery.done") + " " + content.stillSends(v, !m.Direct)
	}
	return v.T("delivery.done")
}
