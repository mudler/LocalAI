package studio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// DefaultHandoverTick is the time between two passes over the handover jobs.
const DefaultHandoverTick = 2 * time.Second

// Why a handover job was stopped or failed, as the job keeps it.
const (
	handoverStoppedByUser       = "user"
	handoverStoppedParentDelete = "parent_deleted"
	handoverStoppedBinding      = "binding"
	handoverStoppedAgentGone    = "agent_gone"
	handoverStoppedAgentPaused  = "agent_paused"
	handoverStoppedSender       = "sender"
	handoverFailedError         = "error"
	handoverFailedInterrupted   = "interrupted"
)

// handoverWarnEvery is the time between two warnings about one job that the
// leader goes on looking at.
const handoverWarnEvery = 10 * time.Minute

// HandoverOptions configures the handover host.
type HandoverOptions struct {
	// Store holds the jobs. Required.
	Store handover.Store
	// Bindings are the connector bindings, which say who the owner is and
	// where a conversation is. Required, on every process, chat workers too.
	Bindings connectors.Store
	// Clock gives the time; nil means time.Now. A test sets a fake one.
	Clock func() time.Time
	// Tick is the time between two passes; zero means DefaultHandoverTick.
	Tick time.Duration
	// Lead says whether this frontend drives the jobs now. With a database,
	// one frontend leads at a time (the host gives it an advisory lock). Nil:
	// always.
	Lead func(ctx context.Context) bool
	// Logger; nil means slog.Default. It never gets the text of a task.
	Logger *slog.Logger
}

// Handovers keeps the handover jobs of the chats: work that an agent hands to
// another saved agent, which does it in a chat of its own.
//
// State mode: single-runner. The jobs are in the shared store. A tool, on any
// process, only writes a job; the frontend that leads drives them. What the
// leader keeps in memory, since when a start or a send of a job fails and when
// it last warned about one, may be lost: the next leader counts again.
type Handovers struct {
	svc *Service
	o   HandoverOptions
	log *slog.Logger

	wake chan struct{}
	done chan struct{}
	once sync.Once

	mu      sync.Mutex
	failing map[string]time.Time // by job ID, or result: and the job ID
	warned  map[string]time.Time // the last warning, by job ID
	pruned  time.Time            // the last time old jobs were forgotten here
}

// NewHandovers returns the handover host of a service. It does nothing until
// Run or Pass is called.
func NewHandovers(svc *Service, o HandoverOptions) (*Handovers, error) {
	if svc == nil || o.Store == nil || o.Bindings == nil {
		return nil, errors.New("studio: the handover host needs a service, a store and the bindings")
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = DefaultHandoverTick
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Handovers{svc: svc, o: o, log: o.Logger, wake: make(chan struct{}, 1), done: make(chan struct{}),
		failing: map[string]time.Time{}, warned: map[string]time.Time{}}, nil
}

// warnDue says whether a job may be warned about again.
func (h *Handovers) warnDue(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.o.Clock()
	if last, ok := h.warned[id]; ok && now.Sub(last) < handoverWarnEvery {
		return false
	}
	h.warned[id] = now
	return true
}

func (h *Handovers) forgetWarning(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.warned, id)
}

// SetHandovers gives the service its handover host. Without one a messaging
// chat cannot start a saved agent.
func (s *Service) SetHandovers(h *Handovers) { s.handovers = h }

// Notify asks Run for a pass at once. It never blocks.
func (h *Handovers) Notify() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Run makes a pass at each tick and at each Notify while this frontend leads,
// until ctx ends or Close is called.
func (h *Handovers) Run(ctx context.Context) {
	tick := time.NewTicker(h.o.Tick)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if h.o.Lead == nil || h.o.Lead(ctx) {
			if err := h.Pass(ctx); err != nil && ctx.Err() == nil {
				h.log.Warn("studio: handover pass failed", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-h.done:
			return
		case <-tick.C:
		case <-h.wake:
		}
	}
}

// Close ends Run.
func (h *Handovers) Close() { h.once.Do(func() { close(h.done) }) }

// handedOver reports whether the sub-agent chat rec works on a job that is not
// over. The server drives it, so what ends its parent's turn does not end it.
// When the store cannot say, a chat that can be a job's worker counts as one:
// stopping its turn would leave a job that says it runs. A job's worker runs as
// a saved agent, and never under an incognito chat.
func (s *Service) handedOver(ctx context.Context, rec session.ChatRecord) bool {
	if s.handovers == nil {
		return false
	}
	j, err := s.handovers.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	switch {
	case errors.Is(err, handover.ErrNotFound):
		return false
	case err != nil:
		s.handovers.log.Warn("studio: could not read the handover job of a chat", "chat", rec.ID, "error", err)
		return rec.AgentID != "" && !s.chatPrivacy(ctx, rec).Incognito()
	}
	return !j.State.Final()
}

// jobOfWorker returns the job of a sub-agent chat, if it has one.
func (s *Service) jobOfWorker(ctx context.Context, rec session.ChatRecord) (handover.Job, bool, error) {
	if s.handovers == nil {
		return handover.Job{}, false, nil
	}
	j, err := s.handovers.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	if errors.Is(err, handover.ErrNotFound) {
		return handover.Job{}, false, nil
	}
	return j, err == nil, err
}

// webWorker reports whether the chat works on a job of a web chat.
func (s *Service) webWorker(ctx context.Context, rec session.ChatRecord) bool {
	j, job, err := s.jobOfWorker(ctx, rec)
	return err == nil && job && webJob(j)
}

// jobsOf returns the jobs that the chat started, by worker chat.
func (s *Service) jobsOf(ctx context.Context, p, conv string) (map[string]handover.Job, error) {
	if s.handovers == nil {
		return nil, nil
	}
	list, err := s.handovers.o.Store.ListParent(ctx, p, conv)
	if err != nil {
		return nil, err
	}
	out := map[string]handover.Job{}
	for _, j := range list {
		out[j.WorkerChat] = j
	}
	return out, nil
}

// openJobs is jobsOf without the jobs that are over.
func (s *Service) openJobs(ctx context.Context, p, conv string) (map[string]handover.Job, error) {
	out, err := s.jobsOf(ctx, p, conv)
	maps.DeleteFunc(out, func(_ string, j handover.Job) bool { return j.State.Final() })
	return out, err
}

// StopWorker stops the job of a worker chat and the turn of that chat. A job
// that is over keeps how it ended. A chat without a job is handover.ErrNotFound.
func (h *Handovers) StopWorker(ctx context.Context, owner, workerChat, reason string) error {
	p := principal(owner)
	j, err := h.o.Store.ByWorker(ctx, p, workerChat)
	if err != nil {
		return err
	}
	// The job ends first, so that nothing starts its worker again.
	if err := h.finish(ctx, j.ID, handover.StateStopped, reason, ""); err != nil {
		return err
	}
	if err := h.svc.Stop(ctx, p, workerChat); err != nil && !errors.Is(err, session.ErrNotFound) {
		return fmt.Errorf("studio: stop the worker of a handover job: %w", err)
	}
	return nil
}

// stopParent stops the jobs of a chat that is being deleted: their workers act
// with the files and the connections of that chat.
func (h *Handovers) stopParent(ctx context.Context, p, conv string) {
	jobs, err := h.svc.openJobs(ctx, p, conv)
	if err != nil {
		h.log.Warn("studio: could not list the handover jobs to stop", "chat", conv, "error", err)
		return
	}
	h.stopWorkers(ctx, p, jobs, handoverStoppedParentDelete)
}

// stopWeb stops the jobs of a web chat that the person stopped. The jobs of a
// messaging chat go on: only their own Stop or the delete of the chat ends
// them.
func (h *Handovers) stopWeb(ctx context.Context, p, conv string) {
	jobs, err := h.svc.webJobs(ctx, p, conv)
	if err != nil {
		h.log.Warn("studio: could not list the handover jobs to stop", "chat", conv, "error", err)
		return
	}
	h.stopWorkers(ctx, p, jobs, handoverStoppedByUser)
}

func (h *Handovers) stopWorkers(ctx context.Context, p string, jobs map[string]handover.Job, reason string) {
	for worker := range jobs {
		if err := h.StopWorker(ctx, p, worker, reason); err != nil {
			h.log.Warn("studio: could not stop a handover job", "chat", worker, "error", err)
		}
	}
}

// webJobs is openJobs without the jobs of a messaging chat.
func (s *Service) webJobs(ctx context.Context, p, conv string) (map[string]handover.Job, error) {
	out, err := s.openJobs(ctx, p, conv)
	maps.DeleteFunc(out, func(_ string, j handover.Job) bool { return !webJob(j) })
	return out, err
}

// changed tells the watchers of the parent chat that a job changed.
func (h *Handovers) changed(j handover.Job) {
	h.svc.bus.Publish(key(j.Owner, j.ParentChat), session.Event{Kind: session.KindHandover, IDs: []string{j.WorkerChat}, Text: j.AgentName})
}

// codes are the codes of the unfinished jobs of a binding and of the requests
// that wait for an answer in them.
func (h *Handovers) codes(ctx context.Context, owner, binding string) map[string]bool {
	list, err := h.o.Store.Working(ctx)
	if err != nil {
		h.log.Warn("studio: could not read the codes of the handover jobs", "binding", binding, "error", err)
	}
	out := map[string]bool{}
	for _, j := range list {
		if j.Owner == owner && j.Route.Binding == binding && !j.State.Final() {
			out[j.Code] = true
			for _, r := range j.Requests {
				if r.Pending() {
					out[r.Code] = true
				}
			}
		}
	}
	return out
}
