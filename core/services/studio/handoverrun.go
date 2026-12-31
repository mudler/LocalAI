package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const (
	// handoverResumes is how often a job goes on after a restart cut its turn.
	handoverResumes     = 3
	handoverRestartText = "The server restarted while you worked. Go on from where you stopped. If the last step did not finish, do it again."
	// handoverStartWindow is how long the starts of a worker turn may fail
	// before the job does. It outlasts a short outage.
	handoverStartWindow = 10 * time.Minute
	// handoverKept is how long a job that is over stays in the store.
	handoverKept = 30 * 24 * time.Hour
	// handoverPruneEvery is the time between two forgettings of old jobs.
	handoverPruneEvery = time.Hour
)

var errHandoverMoved = errors.New("studio: the handover job changed")

// Pass does one round over the stored jobs: it starts the turn a job is owed,
// notes how a turn ended, stops a job that may no longer run and forgets the
// jobs that ended long ago. A second pass at the same time, on another
// frontend, does nothing twice: the claim of the worker's turn and the state of
// the stored job decide.
func (h *Handovers) Pass(ctx context.Context) error {
	if h.svc.admitMutation() != nil {
		return nil
	}
	// A service that closes cuts its turns: the next leader goes on with them.
	if h.svc.isClosed() {
		return nil
	}
	jobs, err := h.o.Store.Working(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs {
		if ctx.Err() != nil || h.svc.isClosed() {
			break
		}
		if !j.State.Final() {
			if err := h.step(ctx, j); err != nil {
				errs = append(errs, fmt.Errorf("studio: handover job %s: %w", j.ID, err))
			}
		}
		// A job that just ended owes its notice at once, and a job that ended
		// before a restart still owes it.
		if err := h.deliver(ctx, j); err != nil {
			errs = append(errs, fmt.Errorf("studio: handover job %s: %w", j.ID, err))
		}
	}
	if h.pruneDue() {
		if err := h.o.Store.Prune(ctx, h.o.Clock().Add(-handoverKept)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pruneDue says whether the old jobs are to be forgotten now. They are forgotten
// about once an hour, not at every pass: a job lives 30 days, and a delete at
// each tick of every leader is load that buys nothing.
func (h *Handovers) pruneDue() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.o.Clock()
	if !h.pruned.IsZero() && now.Sub(h.pruned) < handoverPruneEvery {
		return false
	}
	h.pruned = now
	return true
}

// step moves one job that is not over. j is what the pass read; every change
// checks that the stored job still is that.
func (h *Handovers) step(ctx context.Context, j handover.Job) error {
	why, err := h.stopReason(ctx, j)
	if err != nil {
		return err
	}
	if why != "" {
		return h.StopWorker(ctx, j.Owner, j.WorkerChat, why)
	}
	// A request that nobody answered in time ends the job, whatever it does.
	if h.overdue(j) {
		if err := h.finish(ctx, j.ID, handover.StateExpired, "", ""); err != nil {
			return err
		}
		if j.State == handover.StateRunning {
			if err := h.svc.Stop(ctx, j.Owner, j.WorkerChat); err != nil && !errors.Is(err, session.ErrNotFound) {
				return err
			}
		}
		return nil
	}
	if j.State == handover.StateWaitingAnswer || j.State == handover.StateWaitingApproval {
		// Everything a waiting job needs is in the store: no turn runs, and an
		// answer that another process wrote is read here.
		// A job that holds no write has nothing to ask the add-on, and is not
		// read again: it is looked at every few seconds, maybe for a day.
		if slices.ContainsFunc(j.Requests, pendingHold) {
			if j, err = h.closeHolds(ctx, j); err != nil {
				return err
			}
		}
		if _, err := h.settle(ctx, j); err != nil {
			return err
		}
		if !hasPending(j.Requests) && !hasAnswers(j.Requests) {
			return h.change(ctx, j, func(cur *handover.Job) { cur.State = handover.StateRunning })
		}
		return nil
	}
	if j.State != handover.StateRunning {
		return nil
	}
	info, err := h.svc.d.Store.Turn(ctx, j.Owner, j.WorkerChat)
	if err != nil {
		return err
	}
	if info.Running {
		h.refreshGrant(ctx, j)
	}
	pending, err := h.svc.Pending(ctx, j.Owner, j.WorkerChat)
	if err != nil {
		return err
	}
	// The service starts the messages that wait behind a turn that finished.
	// After any other end they go with the next turn, which only a job that
	// resumes has.
	queued := len(pending) > 0 && info.Last.Finished()
	if j.Input != "" {
		given, err := h.svc.saidAfter(ctx, j.WorkerChat, j.InputAfter)
		switch {
		case err != nil:
			return err
		case given:
			return h.change(ctx, j, func(cur *handover.Job) { cur.Input = "" })
		case info.Running || queued:
			return nil
		}
		return h.startWorker(ctx, j)
	}
	if info.Running || queued || h.svc.loopHolds(ctx, j.Owner, j.WorkerChat) {
		return nil
	}
	switch info.Last {
	case store.TurnDone, store.TurnPaused:
		// A worker that asked the person waits for them instead of ending.
		j, err := h.closeHolds(ctx, j)
		if err != nil {
			return err
		}
		if moved, err := h.settle(ctx, j); err != nil || moved {
			return err
		}
		return h.finish(ctx, j.ID, handover.StateDone, "", h.svc.finalText(ctx, j.WorkerChat))
	case store.TurnStopped:
		return h.finish(ctx, j.ID, handover.StateStopped, handoverStoppedByUser, "")
	case store.TurnFailed:
		return h.finish(ctx, j.ID, handover.StateFailed, handoverFailedError, "")
	case store.TurnInterrupted:
		if j.Resumes >= handoverResumes {
			return h.finish(ctx, j.ID, handover.StateFailed, handoverFailedInterrupted, "")
		}
		last, _, err := h.svc.lastSeq(ctx, j.WorkerChat, 0)
		if err != nil {
			return err
		}
		defer h.Notify()
		return h.change(ctx, j, func(cur *handover.Job) {
			cur.Resumes++
			cur.Input, cur.InputAfter = handoverRestartText, last
		})
	}
	return nil
}

// change edits a job that still is as the pass read it. One that moved on is
// left to the next pass.
func (h *Handovers) change(ctx context.Context, j handover.Job, edit func(*handover.Job)) error {
	_, err := h.o.Store.Update(ctx, j.ID, func(cur *handover.Job) error {
		if cur.State != j.State || cur.Input != j.Input || cur.InputAfter != j.InputAfter || cur.Resumes != j.Resumes {
			return errHandoverMoved
		}
		edit(cur)
		cur.Updated = h.o.Clock().UTC()
		return nil
	})
	if errors.Is(err, errHandoverMoved) {
		return nil
	}
	if err == nil {
		h.changed(j)
	}
	return err
}

// finish ends a job and notes what the conversation is owed. A job that is over
// keeps how it ended.
func (h *Handovers) finish(ctx context.Context, id string, state handover.State, reason, result string) error {
	before, err := h.o.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	web := webJob(before)
	sends := state == handover.StateDone && !web && h.sendsFiles(ctx, before)
	// A web chat hears of a result that nothing else brings it: a wait on the
	// worker wakes it with the result, and one that failed or was stopped only
	// raises the event. The wait is looked for before the job is over, while it
	// cannot have fired yet.
	reports := !web || state == handover.StateDone && !h.svc.agentWaitArmed(ctx, before.Owner, before.ParentChat, before.WorkerChat)
	j, err := h.o.Store.Update(ctx, id, func(cur *handover.Job) error {
		if cur.State.Final() {
			return errHandoverMoved
		}
		now := h.o.Clock().UTC()
		cur.State, cur.Reason, cur.Result, cur.Input = state, reason, result, ""
		cur.Updated, cur.Ended = now, now
		// A question or a held write that was not sent yet, or a notice that
		// deliver does not send, is moot once the job is over: nobody can answer
		// it, and it must not hold the end notice or keep the job from being
		// forgotten. A question that a pass claimed already may still go out
		// once, in the narrow window between its claim and this change.
		for i := range cur.Notices {
			if cur.Notices[i].Sent.IsZero() && (!handoverSends(cur.Notices[i].Kind) || handoverAsks(cur.Notices[i].Kind)) {
				cur.Notices[i].Sent = now
			}
		}
		if reports {
			cur.Notices = append(cur.Notices, handover.Notice{ID: newID(), Kind: string(state)})
		}
		// The files go after the result, and only a job that did its work
		// has any to give.
		if sends && len(cur.Files) > 0 {
			cur.Notices = append(cur.Notices, handover.Notice{ID: newID(), Kind: noticeFiles})
		}
		return nil
	})
	if errors.Is(err, errHandoverMoved) {
		return nil
	}
	if err != nil {
		return err
	}
	h.withdrawHolds(ctx, j)
	h.svc.access.clear(j.WorkerChat)
	h.started(j.ID)
	h.forgetWarning(j.ID)
	name := j.AgentName
	if web {
		name = subAgentTitle(j.AgentName, j.Task)
		// A wait on the worker reads the job, so it is due now and not at the
		// end of the worker's turn.
		if h.svc.loops != nil {
			h.svc.loops.JobEnded(ctx, j.Owner, j.ParentChat, j.WorkerChat)
		}
	}
	h.svc.bus.Publish(key(j.Owner, j.ParentChat), session.Event{Kind: session.KindSubAgentDone, IDs: []string{j.WorkerChat}, Text: name})
	h.Notify()
	return nil
}

// sendsFiles reports whether the binding of a job sends files to its
// conversation. A binding that cannot be read sends none.
func (h *Handovers) sendsFiles(ctx context.Context, j handover.Job) bool {
	b, err := h.o.Bindings.GetBinding(ctx, j.Route.Binding)
	return err == nil && b.SendsFiles()
}

// stopReason says why a job may not go on, or "". A store that cannot answer is
// an error, not a reason: an outage stops no job.
func (h *Handovers) stopReason(ctx context.Context, j handover.Job) (string, error) {
	// A web job has no connection to lose.
	if !webJob(j) {
		if _, why, err := h.bindingOf(ctx, j); err != nil || why != "" {
			return why, err
		}
	}
	if h.svc.d.Agents != nil {
		for _, id := range []string{j.BotAgentID, j.AgentID} {
			if id == "" {
				continue
			}
			switch _, err := h.svc.d.Agents.Get(ctx, j.Owner, id); {
			case errors.Is(err, agents.ErrNotFound):
				return handoverStoppedAgentGone, nil
			case err != nil:
				return "", err
			}
		}
	}
	// A delete of a chat stops its jobs, but it can fail to reach them.
	for _, c := range []struct{ id, why string }{{j.ParentChat, handoverStoppedParentDelete}, {j.WorkerChat, handoverStoppedByUser}} {
		switch _, err := h.svc.getChatRaw(ctx, j.Owner, c.id); {
		case errors.Is(err, session.ErrNotFound):
			return c.why, nil
		case err != nil:
			return "", err
		}
	}
	return "", nil
}

// bindingOf returns the connection of a job, or why the job may not use it any
// more.
func (h *Handovers) bindingOf(ctx context.Context, j handover.Job) (connectors.Binding, string, error) {
	b, err := h.o.Bindings.GetBinding(ctx, j.Route.Binding)
	switch {
	case errors.Is(err, connectors.ErrNotFound):
		return b, handoverStoppedBinding, nil
	case err != nil:
		return b, "", err
	case principal(b.Owner) != j.Owner || !b.Enabled || b.CredentialsOnly():
		return b, handoverStoppedBinding, nil
	case !letsIn(b, j.Sender.ID, j.Sender.Username, j.Route.Chat, j.Sender.Direct):
		return b, handoverStoppedSender, nil
	case !b.IsMe(j.Sender.ID, h.o.Clock()):
		// A job starts only for an account the owner marked as their own, so
		// it ends when the mark or the pairing does.
		return b, handoverStoppedSender, nil
	}
	return b, "", nil
}

// workerGrant is what the worker of a job may do now: what the sender who
// started it holds on the connection today, and no more than the starting turn
// held. It reads nothing of the parent chat, whose grant is that of whoever
// wrote last. It is false on a process without connectors, for a web job and
// whenever the rights cannot be told.
func (h *Handovers) workerGrant(ctx context.Context, j handover.Job) (turnGrant, bool) {
	c := h.svc.connectors
	if c == nil || webJob(j) {
		return turnGrant{}, false
	}
	b, why, err := h.bindingOf(ctx, j)
	if err != nil || why != "" {
		return turnGrant{}, false
	}
	var start workerctl.ChatGrant
	if err := json.Unmarshal(j.Grant, &start); err != nil {
		return turnGrant{}, false
	}
	live := c.grantFor(ctx, b, contract.ConnectorMessage{
		Chat: j.Route.Chat, Thread: j.Route.Thread, Direct: j.Sender.Direct,
		SenderID: j.Sender.ID, SenderUsername: j.Sender.Username, Roles: slices.Clone(j.Sender.Roles),
	})
	return live.merge(grantOf(&start)), true
}

// holdWorkerGrant gives the turn of a job's worker its rights, also a turn that
// the worker starts itself, as the end of its wait does. A process without
// connectors keeps what came with the start. Another sub-agent is left alone.
func (s *Service) holdWorkerGrant(ctx context.Context, rec session.ChatRecord) {
	h := s.handovers
	if h == nil || rec.Kind != session.KindSubAgent || rec.Origin != session.OriginConnector || rec.AgentID == "" {
		return
	}
	j, err := h.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	switch {
	case errors.Is(err, handover.ErrNotFound):
		return
	case err != nil:
		h.log.Warn("studio: could not read the handover job of a chat", "chat", rec.ID, "error", err)
	case !j.State.Final():
		if s.connectors == nil {
			return
		}
		if g, ok := h.workerGrant(ctx, j); ok {
			s.access.set(rec.ID, g)
			return
		}
	}
	s.access.clear(rec.ID)
}

// refreshGrant renews the grant of a worker turn that runs on this process.
// Tool calls read the grant when they are made, and a held grant ends after
// grantTTL, so a turn that works for hours would lose its tools. Each pass
// takes the rights again, which also applies a connection that was narrowed
// during the turn. Any error clears the grant: the worker then holds nothing.
//
// A turn on a chat worker is out of reach: the grant lives in the memory of
// that process and no message renews it. It keeps the grant of its start,
// which ends after grantTTL and then fails closed. A start that sends the grant
// with it is the only way to give it one.
func (h *Handovers) refreshGrant(ctx context.Context, j handover.Job) {
	if h.svc.connectors == nil || h.svc.d.Workers != nil {
		return
	}
	if g, ok := h.workerGrant(ctx, j); ok {
		h.svc.access.set(j.WorkerChat, g)
		return
	}
	h.svc.access.clear(j.WorkerChat)
}

// startWorker starts the turn that a job is owed.
func (h *Handovers) startWorker(ctx context.Context, j handover.Job) error {
	if g, ok := h.workerGrant(ctx, j); ok {
		h.svc.access.set(j.WorkerChat, g)
		ctx = withTurnGrant(ctx, g)
	} else {
		h.svc.access.clear(j.WorkerChat)
	}
	_, err := h.svc.sendHandoverTurn(ctx, j.Owner, j.WorkerChat, j.Input)
	switch {
	case err == nil:
		h.started(j.ID)
		return nil
	case errors.Is(err, ErrWorkerFull), ctx.Err() != nil, h.svc.isClosed():
		return nil
	case errors.Is(err, ErrAgentPaused):
		// Ended now: it must not start by itself once the agent is resumed.
		return h.finish(ctx, j.ID, handover.StateStopped, handoverStoppedAgentPaused, "")
	}
	since, first := h.startFailed(j.ID)
	switch {
	case first:
		return err
	case h.o.Clock().Sub(since) < handoverStartWindow:
		return nil
	}
	h.log.Warn("studio: a handover job could not start its worker", "job", j.ID, "error", err)
	return h.finish(ctx, j.ID, handover.StateFailed, handoverFailedError, "")
}

// startFailed notes a failed start and returns when the first one was.
func (h *Handovers) startFailed(id string) (since time.Time, first bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	since, ok := h.failing[id]
	if !ok {
		since = h.o.Clock()
		h.failing[id] = since
	}
	return since, !ok
}

func (h *Handovers) started(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.failing, id)
}

// sendHandoverTurn gives the worker chat of a job the text it is owed, on a
// chat worker when there is one, as SendBackground does for an unattended
// message. The message has no sender: nobody wrote it, so the turn can do
// nothing that needs the owner's own words.
func (s *Service) sendHandoverTurn(ctx context.Context, p, conv, text string) (SendResult, error) {
	if s.d.Workers == nil {
		return s.startHandoverTurn(ctx, p, conv, text)
	}
	req := workerctl.ChatStartRequest{Principal: p, ChatID: conv, Text: text, Handover: true}
	if g, ok := turnGrantFrom(ctx); ok {
		req.Grant = g.wire()
	}
	reply, err := s.d.Workers.StartChat(ctx, req)
	switch {
	case notStarted(err):
		s.log.Info("studio: no chat worker took the start, running it here", "chat", conv)
		return s.startHandoverTurn(ctx, p, conv, text)
	case err != nil:
		return SendResult{}, fmt.Errorf("studio: start the turn on a chat worker: %w", err)
	case reply.Full:
		return SendResult{}, ErrWorkerFull
	case reply.Paused:
		return SendResult{}, ErrAgentPaused
	case reply.Error != "":
		return SendResult{}, fmt.Errorf("%w: %s", ErrWorkerRefused, reply.Error)
	}
	return SendResult{Started: reply.Started}, nil
}

// startHandoverTurn runs the turn here, if the job is still owed it. Unlike
// send it queues nothing: two processes that drive the same job would else give
// the worker the same words twice. The claim of the turn makes the check and
// the start one step.
func (s *Service) startHandoverTurn(ctx context.Context, p, conv, text string) (SendResult, error) {
	h := s.handovers
	if h == nil {
		return SendResult{}, errors.New("studio: this process has no handover host")
	}
	id, err := s.claimHandoverTurn(ctx, p, conv, text)
	if err != nil || id == "" {
		return SendResult{}, err
	}
	// A stop that came while the turn was starting found nothing to stop.
	if j, err := h.o.Store.Get(ctx, id); err == nil && j.State.Final() {
		if err := s.stopLocal(ctx, p, conv); err != nil {
			return SendResult{}, err
		}
	}
	return SendResult{Started: true}, nil
}

// claimHandoverTurn starts the turn and returns the ID of its job, or "" when
// there is nothing to start.
func (s *Service) claimHandoverTurn(ctx context.Context, p, conv, text string) (string, error) {
	unlock := s.lock(key(p, conv))
	defer unlock()
	// A claim that is given back leaves the chat as it was.
	last := store.TurnDone
	if info, err := s.d.Store.Turn(ctx, p, conv); err == nil && info.Last != "" {
		last = info.Last
	}
	runID := newID()
	switch err := s.claimTurn(ctx, p, conv, runID); {
	case errors.Is(err, store.ErrTurnRunning), errors.Is(err, store.ErrAgentBusy):
		return "", nil
	case err != nil:
		return "", err
	}
	j, err := s.handovers.o.Store.ByWorker(ctx, p, conv)
	given := false
	if err == nil {
		given, err = s.saidAfter(ctx, conv, j.InputAfter)
	}
	if err != nil || given || j.State != handover.StateRunning || j.Input != text {
		if rerr := s.giveBackTurn(ctx, p, conv, runID, last); rerr != nil {
			s.log.Warn("studio: could not give back the claim of a handover turn", "chat", conv, "error", rerr)
		}
		return "", err
	}
	if g, ok := turnGrantFrom(ctx); ok {
		s.access.set(conv, g)
	}
	if err := s.startClaimed(ctx, p, conv, runID, session.Message{Text: text}); err != nil {
		return "", err
	}
	return j.ID, nil
}

// handoverPage is how many entries of a worker's transcript are read at once.
const handoverPage = 500

// saidAfter reports whether the transcript has a message after seq.
func (s *Service) saidAfter(ctx context.Context, conv string, seq int64) (bool, error) {
	for {
		entries, err := s.d.Store.Entries(ctx, conv, seq, handoverPage)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(entries, func(e session.Entry) bool { return e.Role == session.RoleUser }) {
			return true, nil
		}
		if len(entries) < handoverPage {
			return false, nil
		}
		seq = entries[len(entries)-1].Seq
	}
}
