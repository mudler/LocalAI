package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// PlanFilesForTest is planFiles for the specs.
func (c *Connectors) PlanFilesForTest(ctx context.Context, b connectors.Binding, fs []connectors.OutboundFile) ([]connectors.OutboundFile, []contract.MessageFileResult) {
	return c.planFiles(ctx, b, fs)
}

// RepliesActiveForTest reports whether a reply to a connector message is
// still being delivered. A chat turn that has ended is not enough to say
// that a connector is idle: the reply flag clears a moment after the turn
// ends, and a command that comes in that gap is refused as busy.
func (c *Connectors) RepliesActiveForTest() bool {
	c.smu.Lock()
	defer c.smu.Unlock()
	for _, st := range c.senders {
		if st.active {
			return true
		}
	}
	return false
}

// HoldJoiningMessagesForTest runs f for every message that joins a running
// reply, after the reply has been told and before the message reaches the
// chat. It sets the hook before any message comes in.
func (c *Connectors) HoldJoiningMessagesForTest(f func()) { c.beforeJoin = f }

// HoldNextTurnForTest runs f in the step that starts the next turn from the
// waiting messages, before it takes the chat. It sets the hook before any
// message comes in.
func (s *Service) HoldNextTurnForTest(f func()) { s.beforeNext = f }

// OnSettleForTest runs f after each check whether a reply may give its chat
// up, with the outcome. It sets the hook before any message comes in.
func (c *Connectors) OnSettleForTest(f func(settled bool)) { c.afterSettle = f }

// HoldSettleForTest runs f in each check whether a reply may give its chat up,
// between the two reads of the chat. It sets the hook before any message comes
// in.
func (c *Connectors) HoldSettleForTest(f func()) { c.betweenSettleReads = f }

// HeldGrantView is the part of a turn grant that the specs of the sender
// mixing read.
type HeldGrantView struct {
	Senders, Caps []string
	Paired        bool
}

// HeldGrantForTest returns the grant that this process holds for a chat now.
func (s *Service) HeldGrantForTest(chat string) (HeldGrantView, bool) {
	g, ok := s.access.get(chat)
	return HeldGrantView{Senders: g.Senders, Caps: g.Caps, Paired: g.Paired}, ok
}

// ServeStartForTest runs a start as a frontend sends it to a chat worker:
// one message from one sender, with the grant the frontend computed for it.
func (s *Service) ServeStartForTest(ctx context.Context, user, chat, text, sender string, g HeldGrantView) (started, waiting bool, errText string) {
	rep := s.ServeStart(ctx, workerctl.ChatStartRequest{
		Principal: user, ChatID: chat, Text: text,
		Sender: &workerctl.ChatSender{ID: sender},
		Grant:  &workerctl.ChatGrant{Binding: "b", Senders: g.Senders, Caps: g.Caps, Paired: g.Paired},
	})
	return rep.Started, rep.Waiting, rep.Error
}

// CarriedForTest is the grant that a turn taking the waiting message p of a
// chat would hold, and whether the message comes from a connector.
func (s *Service) CarriedForTest(chat string, p store.Pending) (HeldGrantView, bool) {
	g, ok := s.access.carried(chat, false, nil, nil, []store.Pending{p})
	return HeldGrantView{Senders: g.Senders, Caps: g.Caps, Paired: g.Paired}, ok
}

// WaitingGrantsForTest counts the grants this process keeps for the waiting
// messages of a chat.
func (s *Service) WaitingGrantsForTest(chat string) int {
	s.access.mu.Lock()
	defer s.access.mu.Unlock()
	return len(s.access.waiting[chat])
}

// SealTokenForTest seals a token as a stored binding holds it.
func (c *Connectors) SealTokenForTest(ctx context.Context, b connectors.Binding, token string) ([]byte, error) {
	s, err := c.sealerFor(ctx)
	if err != nil {
		return nil, err
	}
	return s.Seal(connectors.AAD(b.ID, b.Owner), []byte(token))
}

// PlacesKeyForTest is placesKey for the specs.
func (c *Connectors) PlacesKeyForTest(ctx context.Context, b connectors.Binding) (string, bool) {
	return c.placesKey(ctx, b)
}

// ReportToParentForTest brings the result of a sub-agent to a chat.
func (s *Service) ReportToParentForTest(ctx context.Context, user, conv, title, result string) error {
	return s.reportToParent(ctx, principal(user), conv, session.Message{Text: subAgentFinished(title, result)})
}
