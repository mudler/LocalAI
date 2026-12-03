package engine

import (
	"errors"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// settle ends the run when nothing is left to do, or sets it running or
// waiting.
func (st *runState) settle() error {
	runN, _ := st.t.count(st.run.ID, "")
	all := true
	for _, id := range st.p.order {
		if sr := st.recs[id]; sr == nil || !sr.Status.Finished() {
			all = false
			break
		}
	}
	switch {
	case all && st.failure == "":
		return st.finish(workflows.StatusDone, "")
	case st.failure != "" && runN == 0:
		return st.finish(workflows.StatusFailed, st.failure)
	case all:
		return st.finish(workflows.StatusFailed, st.failure)
	}
	want := workflows.StatusRunning
	if runN == 0 && st.retries == 0 && st.waiting > 0 {
		want = workflows.StatusWaiting
	}
	if want != st.run.Status {
		st.run.Status = want
		if err := st.updateRun(st.run); err != nil || st.finished {
			return err
		}
		if want == workflows.StatusWaiting {
			st.emit(EventRunWaiting, "", EventData{})
		}
	}
	return nil
}

// finish ends the run: it stops what waits, cancels what runs, writes the
// last event, and clears the run's details at once when the workflow keeps
// none.
func (st *runState) finish(status workflows.Status, msg string) error {
	r := st.run
	r.Status, r.Error, r.Ended = status, msg, st.now
	if r.Started.IsZero() {
		r.Started = st.now
	}
	if err := st.updateRun(r); err != nil || st.finished {
		return err
	}
	st.run = r
	st.forget()
	if err := st.e.closeWaits(st.ctx, r.ID); err != nil {
		return err
	}
	st.emit(EventRunEnded, "", EventData{Status: status, Error: msg})
	st.e.ended(st.ctx, r)
	if st.p != nil && st.p.wf.KeepDetails <= 0 {
		if _, err := st.e.o.Store.ClearDetails(st.ctx, r.WorkflowID, st.now.Add(time.Nanosecond)); err != nil {
			return err
		}
	}
	return nil
}

// updateRun writes the status of the run. When the run has finished in the
// store meanwhile (stopped by hand, or ended by another leader), that end
// stands: the pass forgets the run and writes nothing more for it.
func (st *runState) updateRun(r workflows.Run) error {
	err := st.e.o.Store.UpdateRun(st.ctx, r)
	if errors.Is(err, store.ErrFinished) {
		st.forget()
		return nil
	}
	return err
}

// forget ends the pass over the run: it cancels the steps this term runs
// for it and drops what the term keeps of it.
func (st *runState) forget() {
	st.finished = true
	st.t.cancelRun(st.run.ID)
	st.e.vals.drop(st.run.ID)
	delete(st.t.signals, st.run.ID)
	delete(st.t.sigAfter, st.run.ID)
}

// ChainOf is the chain of reactions that the calls of a run's steps stand at:
// an event that a step makes an add-on emit is one hop further than the run.
// A run that no event of a chain started begins one at its own ID.
func ChainOf(r workflows.Run) contract.EventChain {
	trace := r.Trace
	if trace == "" {
		trace = r.ID
	}
	return contract.EventChain{Trace: trace, Hops: r.Hops}.Next()
}
