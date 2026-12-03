package engine

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Types of RunEvent.
const (
	EventRunQueued  = "run_queued"
	EventRunStarted = "run_started"
	// EventRunEnded is the last event of a run: Data has its Status and
	// Error.
	EventRunEnded       = "run_ended"
	EventRunWaiting     = "run_waiting"
	EventStepStarted    = "step_started"
	EventStepWaiting    = "step_waiting"
	EventStepResumed    = "step_resumed"
	EventStepDone       = "step_done"
	EventStepFailed     = "step_failed"
	EventStepRetry      = "step_retry"
	EventStepSkipped    = "step_skipped"
	EventStepStopped    = "step_stopped"
	EventItemsCapped    = "items_capped"
	EventApprovalAsked  = "approval_asked"
	EventApprovalWarned = "approval_warned"
	// EventApprovalSkipped records an approval that the server switch
	// turned off (the rule of the configuration switch).
	EventApprovalSkipped  = "approval_skipped"
	EventApprovalAnswered = "approval_answered"
	EventApprovalTimedOut = "approval_timed_out"
	EventSignal           = "step_signal"
	EventSignalUsed       = "step_signal_used"
)

// EventData is the Data of a RunEvent. It holds metadata only, never the
// content of a run, so the events are kept at every privacy level.
type EventData struct {
	Item     *int             `json:"item,omitempty"`
	Attempt  int              `json:"attempt,omitempty"`
	Status   workflows.Status `json:"status,omitempty"`
	Error    string           `json:"error,omitempty"`
	Reason   string           `json:"reason,omitempty"`
	Until    time.Time        `json:"until,omitzero"`
	Approval string           `json:"approval,omitempty"`
	Answer   string           `json:"answer,omitempty"`
	By       string           `json:"by,omitempty"`
	// Total and Cap: a for-each step with more items than it runs.
	Total  int          `json:"total,omitempty"`
	Cap    int          `json:"cap,omitempty"`
	Signal *node.Signal `json:"signal,omitempty"`
	// Seq is the event a step_signal_used consumed.
	Seq int64 `json:"seq,omitempty"`
}

func itemPtr(i int) *int { return &i }

// emit appends an event and sends the notice. A failed append is logged:
// the run goes on, and the store's state stays the truth.
func (e *Engine) emit(ctx context.Context, runID, typ, stepID string, d EventData) {
	raw, err := json.Marshal(d)
	if err != nil {
		return
	}
	if string(raw) == "{}" {
		raw = nil
	}
	if _, err := e.o.Store.AppendEvent(ctx, workflows.RunEvent{RunID: runID, TS: e.now(), Type: typ, StepID: stepID, Data: raw}); err != nil {
		xlog.Warn("workflows: write a run event", "run", runID, "type", typ, "error", err)
		return
	}
	e.hub.wake(runID)
	if e.o.Notice != nil {
		e.o.Notice(runID)
	}
}

// hub wakes the followers of runs in this process.
type hub struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func newHub() *hub { return &hub{subs: map[string]map[chan struct{}]struct{}{}} }

func (h *hub) sub(runID string) chan struct{} {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[runID] == nil {
		h.subs[runID] = map[chan struct{}]struct{}{}
	}
	h.subs[runID][ch] = struct{}{}
	return ch
}

func (h *hub) unsub(runID string, ch chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs[runID], ch)
	if len(h.subs[runID]) == 0 {
		delete(h.subs, runID)
	}
}

func (h *hub) wake(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[runID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Follower reads the events of one run as they come, for a live view such
// as SSE: each call of Next gives the events after the last one it gave.
// It reads the store, so it works on any frontend; a notice (Wake) makes
// it read at once, and without one it reads every FollowPoll.
type Follower struct {
	e     *Engine
	runID string
	after int64
	ch    chan struct{}
	ended bool
	// over is when the run was first seen finished with no event left to
	// read; zero before.
	over time.Time
}

// Follow follows the events of a run with a Seq after after (0: all).
// Close the Follower when done.
func (e *Engine) Follow(runID string, after int64) *Follower {
	return &Follower{e: e, runID: runID, after: after, ch: e.hub.sub(runID)}
}

// Close stops the Follower.
func (f *Follower) Close() { f.e.hub.unsub(f.runID, f.ch) }

// followBatch bounds one Next.
const followBatch = 200

// Next waits for events and returns them in Seq order. After the run's
// last event it returns io.EOF. It returns ctx's error when ctx ends.
func (f *Follower) Next(ctx context.Context) ([]workflows.RunEvent, error) {
	for {
		if f.ended {
			return nil, io.EOF
		}
		evs, err := f.e.o.Store.Events(ctx, f.runID, f.after, followBatch)
		if err != nil {
			return nil, err
		}
		if len(evs) > 0 {
			f.after = evs[len(evs)-1].Seq
			for _, ev := range evs {
				if ev.Type == EventRunEnded {
					f.ended = true
				}
			}
			return evs, nil
		}
		r, err := f.e.o.Store.GetRun(ctx, f.runID)
		if err != nil {
			return nil, err
		}
		wait := f.e.o.FollowPoll
		if r.Status.Finished() {
			// The run's status is written before its last event: wait up to
			// one poll for that event, then end even without it (a run whose
			// last event could not be written). A notice does not end the
			// wait: it may be one of an event read already.
			if f.over.IsZero() {
				f.over = time.Now()
			}
			left := f.e.o.FollowPoll - time.Since(f.over)
			if left <= 0 {
				f.ended = true
				return nil, io.EOF
			}
			wait = left
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-f.ch:
		case <-t.C:
		}
		t.Stop()
	}
}
