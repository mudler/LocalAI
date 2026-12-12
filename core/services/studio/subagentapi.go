package studio

import (
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// SubAgent is a sub-agent run of a conversation and the state of its turn.
type SubAgent struct {
	Chat session.ChatRecord
	Turn store.TurnInfo
	// Loop is the loop or wait that keeps the run going, nil when none does.
	Loop *loops.Loop
}

// SubAgentLimit is how many sub-agents one conversation may run in the
// background at once.
func (s *Service) SubAgentLimit() int { return maxBackgroundChildren }

// SubAgents lists the sub-agent runs of a conversation, oldest first, with
// their state. It reads the store, so it shows runs started on any frontend.
func (s *Service) SubAgents(ctx context.Context, user, parent string) ([]SubAgent, error) {
	p := principal(user)
	if _, err := s.getChatEffective(ctx, p, parent); err != nil {
		return nil, err
	}
	kids, err := s.d.Store.ListChildren(ctx, p, parent)
	if err != nil {
		return nil, err
	}
	// The worker of an open web job is at work until the job is over, also
	// between turns while it waits for a person: the list offers its stop.
	open, err := s.webJobs(ctx, p, parent)
	if err != nil {
		s.log.Warn("studio: could not read the handover jobs of a chat", "chat", parent, "error", err)
	}
	out := make([]SubAgent, 0, len(kids))
	for _, k := range kids {
		info, err := s.d.Store.Turn(ctx, p, k.ID)
		if err != nil {
			continue // deleted meanwhile
		}
		// A sub-agent that waits for its loop is not finished.
		holder := s.holdingLoop(ctx, p, k.ID)
		if _, job := open[k.ID]; job || holder != nil {
			info.Running = true
		}
		out = append(out, SubAgent{Chat: k, Turn: info, Loop: holder})
	}
	return out, nil
}

// subAgent returns the child if it is a sub-agent run of parent, else ErrNotFound.
func (s *Service) subAgent(ctx context.Context, p, parent, child string) (session.ChatRecord, error) {
	rec, err := s.getChatEffective(ctx, p, child)
	if err != nil {
		return session.ChatRecord{}, err
	}
	if rec.Kind != session.KindSubAgent || rec.ParentID != parent {
		return session.ChatRecord{}, session.ErrNotFound
	}
	return rec, nil
}

// SubAgentMessages reads the transcript of a sub-agent run of a conversation.
func (s *Service) SubAgentMessages(ctx context.Context, user, parent, child string, after int64, limit int) ([]session.Entry, error) {
	p := principal(user)
	if _, err := s.subAgent(ctx, p, parent, child); err != nil {
		return nil, err
	}
	return s.visibleEntries(ctx, child, after, limit)
}

// StopSubAgent ends the running turn of a sub-agent run. The parent goes on;
// the stopped run reaches it as a failed sub-agent. The worker of a handover
// job stops the job, also when no turn of it runs.
func (s *Service) StopSubAgent(ctx context.Context, user, parent, child string) error {
	p := principal(user)
	if _, err := s.subAgent(ctx, p, parent, child); err != nil {
		return err
	}
	if h := s.handovers; h != nil {
		// A job that cannot be read must not pass for none: stopping only the
		// turn would leave it running.
		switch j, err := h.o.Store.ByWorker(ctx, p, child); {
		case errors.Is(err, handover.ErrNotFound):
		case err != nil:
			return fmt.Errorf("studio: read the handover job of a sub-agent: %w", err)
		case !j.State.Final():
			return h.StopWorker(ctx, p, child, handoverStoppedByUser)
		}
	}
	return s.Stop(ctx, p, child)
}
