package studio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// ChatWorkers hands the start of an unattended run to a chat worker, a process
// that runs turns and serves no one at the keyboard. A start that no worker
// listens for returns an error that wraps nodes.ErrNoRoute, and a start that
// reached no worker returns one that wraps messaging.ErrNotDelivered (see
// notStarted). Any other error leaves it unknown whether the turn started. A
// worker's refusal comes back in the reply's Error with a nil error.
type ChatWorkers interface {
	StartChat(ctx context.Context, req workerctl.ChatStartRequest) (*workerctl.ChatStartReply, error)
}

// ErrWorkerRefused means a chat worker answered a start with a refusal. The
// worker is present and nothing started; the text of its error follows.
var ErrWorkerRefused = errors.New("studio: the chat worker refused the start")

// ErrWorkerFull means a chat worker refused a start because it runs
// Deps.MaxWorkerTurns turns already. Nothing started. Its text reaches the
// frontend in the refusal.
var ErrWorkerFull = errors.New("studio: the chat worker runs as many turns as it may")

// SendBackground gives a message to a chat that no person watches at the
// keyboard: a trigger run, a job, a connector message. It is SendWithFiles,
// except that with Deps.Workers a message without files goes to a chat worker,
// which claims and runs the turn. The turn's events and a stop reach it over
// the bus, as they reach another frontend. When no worker listens the turn runs
// here. A message with files is sent here too: the files are saved before the
// turn starts, and they would have to cross the bus.
func (s *Service) SendBackground(ctx context.Context, user, conv, text string, up []session.Upload) (SendResult, error) {
	// An incognito chat lives in the memory of this process: no worker has it.
	if s.d.Workers == nil || len(up) > 0 || s.incognito.Level(conv).Incognito() {
		return s.SendWithFiles(ctx, user, conv, text, up)
	}
	// Refused here: the answer of a chat worker is words only.
	if rec, err := s.getChatRaw(ctx, principal(user), conv); err == nil {
		if err := s.refusePaused(ctx, principal(user), rec.AgentID); err != nil {
			return SendResult{}, err
		}
	}
	req := workerctl.ChatStartRequest{Principal: principal(user), ChatID: conv, Text: text}
	if g, ok := turnGrantFrom(ctx); ok {
		req.Grant = g.wire()
	}
	if w, ok := turnWhoFrom(ctx); ok {
		req.Sender = senderWire(w.Sender)
	}
	req.NoWait = noWait(ctx)
	reply, err := s.d.Workers.StartChat(ctx, req)
	switch {
	case notStarted(err):
		s.log.Info("studio: no chat worker took the start, running it here", "chat", conv)
		return s.SendWithFiles(ctx, user, conv, text, nil)
	case err != nil:
		// The worker may have started the turn: running it here as well could
		// deliver the message twice.
		return SendResult{}, fmt.Errorf("studio: start the turn on a chat worker: %w", err)
	case reply.Busy:
		return SendResult{}, &AgentBusyError{Text: reply.Error}
	case reply.Paused:
		return SendResult{}, ErrAgentPaused
	case reply.Error != "":
		return SendResult{}, fmt.Errorf("%w: %s", ErrWorkerRefused, reply.Error)
	}
	return SendResult{Started: reply.Started, PendingID: reply.PendingID, Waiting: reply.Waiting}, nil
}

// notStarted reports whether a start failed in a way that proves no worker
// started the turn, so that this process may run it: no worker listens, or the
// start reached none (no worker could be reached, or the carrier carries no
// starts).
func notStarted(err error) bool {
	return errors.Is(err, nodes.ErrNoRoute) || errors.Is(err, messaging.ErrNotDelivered)
}

// ServeStart runs a start that a frontend sent to this chat worker. The turn
// runs here as a turn that a person started on this process would: the claim,
// the heartbeat and the next turn from waiting messages are the same.
func (s *Service) ServeStart(ctx context.Context, req workerctl.ChatStartRequest) workerctl.ChatStartReply {
	if req.Principal == "" || req.ChatID == "" {
		return workerctl.ChatStartReply{Error: "a chat start needs the owner and the chat"}
	}
	if s.d.MaxWorkerTurns > 0 {
		s.admit.Lock()
		defer s.admit.Unlock()
		if err := s.checkWorkerRoom(ctx, req.Principal, req.ChatID); err != nil {
			return workerctl.ChatStartReply{Error: err.Error(), Full: errors.Is(err, ErrWorkerFull)}
		}
	}
	if req.Grant != nil {
		// The grant is the one of the sender of this message. It rides the
		// context: a message that waits keeps it, and the turn that carries
		// the message holds the intersection of the grants of its messages.
		// A resumed turn and a handover job's turn have no message to carry
		// it, so they take it from the context once they are claimed.
		ctx = withTurnGrant(ctx, grantOf(req.Grant))
	} else if req.Handover {
		// A handover job reads its own stored grant, never the chat's.
		s.access.clear(req.ChatID)
	}
	if req.Sender != nil {
		ctx = withTurnWho(ctx, turnWho{Sender: senderOf(req.Sender)})
	} else if req.Grant != nil && len(req.Grant.Senders) > 0 {
		// A grant needs a sender to belong to.
		ctx = withTurnWho(ctx, turnWho{Sender: &session.Sender{ID: req.Grant.Senders[0]}})
	}
	if req.NoWait {
		ctx = withNoWait(ctx)
	}
	var res SendResult
	var err error
	switch {
	case req.Handover:
		res, err = s.startHandoverTurn(ctx, req.Principal, req.ChatID, req.Text)
	case req.Resume:
		res, err = s.ResumeInterrupted(ctx, req.Principal, req.ChatID)
	default:
		res, err = s.SendWithFiles(ctx, req.Principal, req.ChatID, req.Text, nil)
	}
	if busy := (*AgentBusyError)(nil); errors.As(err, &busy) {
		return workerctl.ChatStartReply{Error: busy.Text, Busy: true}
	}
	if err != nil {
		return workerctl.ChatStartReply{Error: err.Error(), Paused: errors.Is(err, ErrAgentPaused)}
	}
	if res.Started {
		s.limitWorkerRun(ctx, req.Principal, req.ChatID)
	}
	return workerctl.ChatStartReply{Started: res.Started, PendingID: res.PendingID, Waiting: res.Waiting}
}

// checkWorkerRoom returns ErrWorkerFull when this chat worker runs
// Deps.MaxWorkerTurns turns and the start would begin another one. A start
// for a chat whose turn runs, here or on another process, only adds a waiting
// message, so it is let through. Every turn of the process counts, also one
// that waiting messages started after a start and a sub-agent's.
func (s *Service) checkWorkerRoom(ctx context.Context, p, conv string) error {
	s.mu.Lock()
	n := len(s.runs)
	s.mu.Unlock()
	if n < s.d.MaxWorkerTurns {
		return nil
	}
	info, err := s.d.Store.Turn(ctx, p, conv)
	if err != nil {
		return err
	}
	if info.Running {
		return nil
	}
	return fmt.Errorf("%w: %d of %d running", ErrWorkerFull, n, s.d.MaxWorkerTurns)
}

// limitWorkerRun stops the turn that just started on this chat worker, by
// ServeStart or from the waiting messages after such a turn, once
// Deps.RunLimit has passed for its origin. The frontend that watches the run
// stops it at its own limit through the bus; this bound is for the case where
// that frontend died, and the turn would otherwise run on here without one.
// It does nothing without Deps.RunLimit, that is on a frontend.
func (s *Service) limitWorkerRun(ctx context.Context, p, conv string) {
	if s.d.RunLimit == nil {
		return
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return
	}
	limit := s.d.RunLimit(rec.Origin)
	if limit <= 0 {
		return
	}
	k := key(p, conv)
	s.mu.Lock()
	r := s.runs[k]
	s.mu.Unlock()
	if r == nil {
		return // the turn has ended already
	}
	runID := r.id
	time.AfterFunc(limit, func() {
		s.mu.Lock()
		cur := s.runs[k]
		s.mu.Unlock()
		if cur == nil || cur.id != runID {
			return // that turn ended; a later one is not this start's
		}
		s.log.Warn("studio: a turn on this chat worker ran past its limit and is stopping", "chat", conv, "limit", limit)
		if err := s.stopLocal(context.Background(), p, conv); err != nil {
			s.log.Warn("studio: could not stop a turn past its limit", "chat", conv, "error", err)
		}
	})
}
