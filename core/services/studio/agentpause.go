// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A person can pause a saved agent. No new run of a paused agent starts,
// whatever asks for it: a message, a goal, a trigger, a loop, a sub-agent, an
// add-on or a messaging app. A turn that is running finishes. A shared agent
// is paused for everybody, as the flag is on the owner's record.

// ErrAgentPaused is the refusal of a run of a paused agent. Its stable code is
// contract.HostAgentPaused.
var ErrAgentPaused = errors.New("studio: the agent is paused")

// AgentPausedText is what a person reads when a paused agent refuses a run.
const AgentPausedText = "This agent is paused. Resume it to start new runs."

// agentPausedReason is why a run that did not start is recorded as such.
const agentPausedReason = "the agent is paused"

// addonPausedReason is the reason an add-on reads for a run that the pause
// ended: it starts with the stable code.
const addonPausedReason = contract.HostAgentPaused + ": " + agentPausedReason

// SetAgentPaused pauses or resumes an agent of the user. It is the owner's
// action alone, as an edit of the agent is.
func (s *Service) SetAgentPaused(ctx context.Context, user, id string, paused bool) (agents.Agent, error) {
	if s.d.Agents == nil {
		return agents.Agent{}, ErrAgentsOff
	}
	p := principal(user)
	if err := s.d.Agents.SetPaused(ctx, p, id, paused); err != nil {
		return agents.Agent{}, s.ownerOnly(ctx, user, id, err)
	}
	if paused {
		s.dropPausedLine(ctx, id)
	}
	return s.d.Agents.Get(ctx, p, id)
}

// reportToParent brings the result of a sub-agent to its parent chat. The
// agent of an idle parent may be paused: the result then waits there as a
// message, so that it is not lost.
func (s *Service) reportToParent(ctx context.Context, p, conv string, msg session.Message) error {
	msg.Report = true
	_, err := s.send(ctx, p, conv, msg)
	if !errors.Is(err, ErrAgentPaused) {
		return err
	}
	text := session.ComposeMessage(msg.Text, msg.Note, msg.Attachments)
	switch {
	case msg.SetBy != nil:
		_, err = s.d.Store.AddPendingSetBy(ctx, p, conv, text, msg.To, msg.SetBy)
	case msg.To != nil:
		_, err = s.d.Store.AddPendingTo(ctx, p, conv, text, msg.To)
	default:
		_, err = s.d.Store.AddPending(ctx, p, conv, text)
	}
	return err
}

// refusePaused is ErrAgentPaused when the agent id that principal p runs is
// paused: their own agent, or one shared with them. No id and a deleted agent
// are no refusal; the callers say what they say about those.
func (s *Service) refusePaused(ctx context.Context, p, id string) error {
	if id == "" || s.d.Agents == nil {
		return nil
	}
	ag, err := s.d.Agents.Get(ctx, p, id)
	if errors.Is(err, agents.ErrNotFound) {
		ag, err = s.d.Agents.GetShared(ctx, id)
	}
	switch {
	case errors.Is(err, agents.ErrNotFound):
		return nil
	case err != nil:
		return err
	case ag.Paused:
		return ErrAgentPaused
	}
	return nil
}

// refusePausedChat is refusePaused for the agent of a chat.
func (s *Service) refusePausedChat(ctx context.Context, p, conv string) error {
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return err
	}
	return s.refusePaused(ctx, p, rec.AgentID)
}

// dropPausedLine takes the runs that wait for the agent out of its line, so
// that none of them starts while it is paused or catches up after it.
func (s *Service) dropPausedLine(ctx context.Context, agentID string) {
	line, err := s.d.Store.WaitLine(ctx, agentID)
	if err != nil {
		s.log.Warn("studio: could not read the line of a paused agent", "agent", agentID, "error", err)
		return
	}
	for _, w := range line {
		unlock := s.lock(key(w.Principal, w.ChatID))
		s.leaveLinePaused(ctx, w.Principal, w.ChatID)
		unlock()
	}
}

// leaveLinePaused takes a chat out of the line of its paused agent. In a chat
// of a person the words stay as waiting messages, as after a Stop. A run that
// nobody watches is ended, so that whatever follows it hears why. The caller
// holds the lock of the chat.
func (s *Service) leaveLinePaused(ctx context.Context, p, conv string) {
	leave := func() {
		if err := s.d.Store.LeaveWaitLine(ctx, p, conv); err != nil {
			s.log.Warn("studio: could not take a chat out of the line of a paused agent", "chat", conv, "error", err)
		}
	}
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil || rec.Origin == "" {
		leave()
		return
	}
	s.dropWaiting(p, conv)
	// Claimed before it leaves the line: a follower that finds it in neither
	// place would take it as stopped by the person.
	runID := newID()
	err = s.d.Store.ClaimTurn(ctx, p, conv, runID)
	leave()
	if err != nil {
		return // a turn is running: it ends by itself
	}
	if rec.Origin == session.OriginAddon {
		s.addonRunsState.reasons.Store(conv, addonPausedReason)
	}
	if err := s.releaseTurn(ctx, p, conv, runID, store.TurnFailed); err != nil {
		s.log.Warn("studio: could not end a run of a paused agent", "chat", conv, "error", err)
	}
	k := key(p, conv)
	s.bus.Publish(k, session.Event{Kind: session.KindTurnStart, RunID: runID})
	s.bus.Publish(k, session.Event{Kind: session.KindError, RunID: runID, Text: agentPausedReason})
	s.bus.Publish(k, session.Event{Kind: session.KindTurnEnd, RunID: runID})
}
