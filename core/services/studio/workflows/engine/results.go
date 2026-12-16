package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// apply records the end of one call of Run or Resume.
func (st *runState) apply(r result) error {
	defer st.t.done(r.key)
	sr := st.find(r.key)
	if sr == nil || sr.Status != workflows.StatusRunning {
		return nil
	}
	sp := st.p.steps[r.key.step]
	switch {
	case r.err != nil:
		return st.fail(sp, sr, r.err, false)
	case r.res.Wait != nil:
		w := *r.res.Wait
		raw, err := json.Marshal(w)
		if err != nil {
			return st.fail(sp, sr, fmt.Errorf("the step's wait cannot be stored: %w", err), true)
		}
		sr.Status, sr.Wait, sr.Deadline = workflows.StatusWaiting, raw, w.Until
		if err := st.update(sr); err != nil {
			return err
		}
		st.emit(EventStepWaiting, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt, Reason: w.Reason, Until: w.Until})
		return nil
	}
	size, err := checkBudget(r.res.Out)
	if err == nil && st.size+size > RunBudget {
		err = fmt.Errorf("the values of the run are larger than %d MiB", RunBudget>>20)
	}
	if err != nil {
		return st.fail(sp, sr, err, true)
	}
	if err := checkOut(sp, r.res); err != nil {
		return st.fail(sp, sr, err, true)
	}
	st.size += size
	out := r.res.Out
	if out == nil {
		out = node.Values{}
	}
	sr.Status, sr.Ended, sr.Skip, sr.Wait, sr.Deadline = workflows.StatusDone, st.now, r.res.Skip, nil, time.Time{}
	if st.keep {
		sr.Output = encodeValues(out)
	} else {
		st.e.vals.set(st.run.ID, sr.StepID, sr.Item, nil, out)
	}
	if err := st.update(sr); err != nil {
		return err
	}
	st.emit(EventStepDone, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt})
	return nil
}

// checkOut refuses outputs and skips that are not out fields of the kind:
// a line could not read them, and a skip of an unknown field skips nothing.
func checkOut(sp *stepPlan, res node.Result) error {
	known := map[string]bool{}
	for _, f := range sp.kindOut {
		known[f.Path] = true
	}
	for k := range res.Out {
		if !known[k] {
			return fmt.Errorf("the step gave %q, which is not one of its outputs", k)
		}
	}
	for _, k := range res.Skip {
		if !known[k] {
			return fmt.Errorf("the step skipped %q, which is not one of its outputs", k)
		}
	}
	return nil
}

const notRetried = "Not retried: it may already have happened"

// fail records a failed attempt, as final or to be tried again.
func (st *runState) fail(sp *stepPlan, sr *workflows.StepRun, err error, final bool) error {
	if errors.Is(err, errStopped) {
		sr.Status, sr.Error, sr.Ended, sr.Deadline = workflows.StatusStopped, "stopped", st.now, time.Time{}
		if uerr := st.update(sr); uerr != nil {
			return uerr
		}
		st.emit(EventStepStopped, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt})
		return nil
	}
	msg := err.Error()
	retry := false
	if !final {
		switch {
		case errors.Is(err, node.ErrUnavailable):
			retry = true
		case errors.Is(err, node.ErrUnclear), errors.Is(err, context.DeadlineExceeded):
			if !sp.effects.Changes() || sp.effects.Idempotent {
				retry = true
			} else {
				msg += ". " + notRetried
			}
		}
	}
	sr.Status, sr.Error, sr.Ended, sr.Wait = workflows.StatusFailed, msg, st.now, nil
	sr.Deadline = time.Time{}
	if retry && sr.Attempt <= sp.step.Retry.Attempts {
		sr.Deadline = st.now.Add(sp.step.Retry.Backoff * time.Duration(sr.Attempt))
		if err := st.update(sr); err != nil {
			return err
		}
		st.emit(EventStepRetry, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt, Error: msg, Until: sr.Deadline})
		return nil
	}
	if err := st.update(sr); err != nil {
		return err
	}
	st.emit(EventStepFailed, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt, Error: msg})
	return nil
}

// applyStray records the results of a run that is no longer active: the
// run ended while its steps ran.
func (e *Engine) applyStray(ctx context.Context, t *term, runID string, rs []result) error {
	recs, err := e.o.Store.StepRuns(ctx, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		}
		for _, r := range rs {
			t.done(r.key)
		}
		return err
	}
	for _, r := range rs {
		t.done(r.key)
		for i := range recs {
			sr := recs[i]
			if sr.StepID != r.key.step || sr.Item != r.key.item || sr.Attempt != r.key.attempt || sr.Status != workflows.StatusRunning {
				continue
			}
			sr.Ended, sr.Deadline = e.now(), time.Time{}
			switch {
			case r.err == nil && r.res.Wait == nil:
				sr.Status = workflows.StatusDone
			case r.err != nil && !errors.Is(r.err, errStopped):
				sr.Status, sr.Error = workflows.StatusFailed, r.err.Error()
			default:
				sr.Status, sr.Error = workflows.StatusStopped, "stopped"
			}
			if err := e.o.Store.UpdateStep(ctx, sr); err != nil {
				return err
			}
		}
	}
	return nil
}

// overTime gives the error of a run past its time limit. Time spent
// waiting for an answer to an approval does not count.
func (st *runState) overTime() (string, error) {
	limit := st.p.wf.Limits.RunTimeout
	if limit <= 0 {
		limit = DefaultRunTimeout
	}
	if st.run.Started.IsZero() || st.now.Sub(st.run.Started) <= limit {
		return "", nil
	}
	var waited time.Duration
	for _, sr := range st.recs {
		id := approvalOf(*sr)
		if id == "" {
			continue
		}
		a, err := st.approval(id)
		if err != nil {
			return "", err
		}
		end := a.AnsweredAt
		if a.Answer == "" {
			end = st.now
		}
		waited += end.Sub(a.Created)
	}
	if st.now.Sub(st.run.Started)-waited <= limit {
		return "", nil
	}
	return fmt.Sprintf("the run took longer than its limit of %s", limit), nil
}

func (st *runState) approval(id string) (workflows.Approval, error) {
	if a, ok := st.t.approvals[id]; ok {
		return a, nil
	}
	a, err := st.e.o.Store.GetApproval(st.ctx, id)
	if err != nil {
		return a, err
	}
	if a.Answer != "" {
		st.t.approvals[id] = a
	}
	return a, nil
}

func (st *runState) maxParallel() int {
	if n := st.p.wf.Limits.MaxParallel; n > 0 {
		return n
	}
	return DefaultMaxParallel
}

func (st *runState) maxSteps() int {
	if n := st.p.wf.Limits.MaxStepsPerRun; n > 0 {
		return n
	}
	return DefaultMaxStepsPerRun
}
