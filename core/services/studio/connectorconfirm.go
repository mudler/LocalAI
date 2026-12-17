package studio

import (
	"context"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// answerPhrase answers a proposal when the whole message is a short answer
// (see ParseReply): "yes", "ok", "cancel", or a word with the code of the
// proposal. It writes the answer back and reports true; for any other message,
// and for a bare word when nothing waits, it does nothing, so the text goes to
// the agent as usual. The text is the sender's own message: nothing the agent
// read or fetched can reach this path. Who may answer is decided by the
// capability gate, not here.
func (c *Connectors) answerPhrase(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) bool {
	// A button of an add-on's message names a token of the host; it goes to
	// that add-on and to nothing else.
	if strings.HasPrefix(m.Action, contract.DelegatedActionsPrefix) {
		say(c.answerAddonTap(ctx, b, m, v))
		return true
	}
	if strings.HasPrefix(m.Action, deliveryActionPrefix) {
		say(c.tapDelivery(ctx, b, m, v))
		return true
	}
	// What answers a held write of a worker is taken before any other rule, so
	// that it never decides something else that waits in the chat.
	if c.answerApproval(ctx, b, m, say, v) {
		return true
	}
	// A reply to a question of a worker, or a message that starts with the code
	// of one, answers it. The host writes the answer to the job and the model
	// never reads the message. The caller passes no message with media.
	if c.answerHandover(ctx, b, m, say, v) {
		return true
	}
	if c.answerHostPhrase(ctx, b, m, say, v) {
		return true
	}
	// A word that no rule of the host took may stand for an action of an
	// add-on's message in this chat.
	return c.answerAddonWord(ctx, b, m, say, v)
}

// answerHostPhrase answers the words and buttons of the host itself.
func (c *Connectors) answerHostPhrase(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) bool {
	// The reminders of add-on things go first: their buttons are unknown ones
	// to the next rule.
	if reply, handled := c.answerThing(ctx, b, m, v); handled {
		say(reply)
		return true
	}
	// A button of a reminder, or the words that stand for one, is answered
	// by the host with no model.
	if reply, handled := c.answerReminder(ctx, b, m, v); handled {
		say(reply)
		return true
	}
	verb, code, ok := ParseReply(m.Text)
	isUndo := isUndoReply(m.Text)
	if !ok {
		return false
	}
	// A write of an add-on that waits in this chat is answered first, since a
	// bare word with one waiting must not be taken by anything else.
	if reply, handled := c.answerHolds(ctx, b, m, verb, code, v); handled {
		say(reply)
		return true
	}
	// Change proposals (a note, a profile, a skill, a page, the dashboard) are
	// looked at first, since a bare word with a change waiting must not be
	// taken by a trigger alone. They return handled false when nothing waits
	// here, or when the code is not theirs.
	if reply, handled := c.answerChanges(ctx, b, m, verb, code, isUndo, v); handled {
		say(reply)
		return true
	}
	h := c.svc.triggers
	if h == nil {
		if code == "" {
			if reply, ok := c.lapsedHoldReply(ctx, b, m, v); ok {
				say(reply)
				return true
			}
		}
		return false
	}
	reply, handled := h.AnswerByPhrase(ctx, PhraseFrom{Binding: b.ID, Owner: b.Owner, Agent: b.AgentID,
		Chat: m.Chat, Direct: m.Direct, Thread: m.Thread, Sender: m.SenderID, Username: m.SenderUsername, Roles: m.Roles, Voice: v}, verb, code)
	if handled {
		say(reply)
		return true
	}
	if code == "" {
		if reply, ok := c.lapsedHoldReply(ctx, b, m, v); ok {
			say(reply)
			return true
		}
	}
	return false
}
