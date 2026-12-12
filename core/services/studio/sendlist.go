package studio

import (
	"context"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// A saved agent may list the destinations it may send to (agents.Agent.SendTo).
// An agent without a list is not restricted here. With a list, send_message and
// the loop reports of the agent's turns reach only those channels, and the
// listing stands in for the talkback.channels grant of the agent of the bot.
// Every other check of sendowner.go stays, and is made at each send.

// sendList is the list that applies to one turn. The zero value restricts
// nothing.
type sendList struct {
	limited bool
	// to is the usable part of the list; it may be empty, and then nothing may
	// be sent.
	to []agents.SendTarget
}

// sendListOf reads the list of the agent that a turn of user runs as. It fails
// closed: an agent that cannot be read, and the agent of another person, leave
// nothing to send to.
func (s *Service) sendListOf(ctx context.Context, user, agentID string) sendList {
	if agentID == "" {
		return sendList{}
	}
	ag, err := s.storedChatAgent(ctx, principal(user), agentID)
	switch {
	case err != nil:
		return sendList{limited: true}
	case len(ag.SendTo) == 0:
		return sendList{}
	case ag.Principal != principal(user):
		return sendList{limited: true}
	}
	return sendList{limited: true, to: ag.SendTo}
}

// listAgent is the agent whose list applies to the sends of the chat rec: none
// for a chat that a connector started, which keeps the rules of the bot.
func listAgent(rec session.ChatRecord) string {
	if rec.Origin == session.OriginConnector {
		return ""
	}
	return rec.AgentID
}

// narrow returns b with only the channels that the list names, and false when
// none is left.
func (l sendList) narrow(b connectors.Binding) (connectors.Binding, bool) {
	if !l.limited {
		return b, true
	}
	b.Channels = slices.DeleteFunc(slices.Clone(b.Channels), func(c connectors.Channel) bool {
		return !slices.Contains(l.to, agents.SendTarget{Connection: b.ID, Channel: c.ID})
	})
	return b, len(b.Channels) > 0
}

// listedSendKey marks the capability question of a destination that the sending
// agent lists: agentGrantSwitch then does not ask for the grant of the bot's
// agent.
type listedSendKey struct{}

func (l sendList) mark(ctx context.Context) context.Context {
	if !l.limited {
		return ctx
	}
	return context.WithValue(ctx, listedSendKey{}, true)
}

// checkSendTo judges the entries that a write adds to the list of an agent: each
// is an approved channel of a connection of the owner that can receive messages.
// An entry the agent already has stays, so a connection that is gone does not
// block every later save; it is checked again at each send anyway.
func (s *Service) checkSendTo(ctx context.Context, owner string, list, stored []agents.SendTarget) error {
	for _, d := range list {
		if d == (agents.SendTarget{}) || slices.Contains(stored, d) {
			continue
		}
		c := s.connectors
		if c == nil {
			return fmt.Errorf("%w: connections to messaging apps are off on this server", agents.ErrInvalid)
		}
		b, ok := c.ownBinding(ctx, owner, d.Connection)
		if !ok {
			return fmt.Errorf("%w: a destination names a connection that is not yours", agents.ErrInvalid)
		}
		if !c.canReceiveReports(ctx, b) {
			return fmt.Errorf("%w: the connection %q cannot receive messages", agents.ErrInvalid, b.Name)
		}
		if ch, ok := b.FindChannel(d.Channel); !ok || ch.ID != d.Channel || !ch.Approved {
			return fmt.Errorf("%w: a destination names a channel that is not approved for the connection %q", agents.ErrInvalid, b.Name)
		}
	}
	return nil
}
