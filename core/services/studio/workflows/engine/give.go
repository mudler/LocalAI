package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// GivenAttempt is the Attempt of the record that holds the outputs given to
// a waiting step from outside the run (Give). It is not an attempt: the
// engine reads it only to hand its outputs to the step.
const GivenAttempt = -1

var (
	// ErrNotWaiting is returned by Give for a step that does not wait.
	ErrNotWaiting = errors.New("workflows: the step does not wait for a result")
	// ErrGiven is returned by Give when the step got its outputs already.
	ErrGiven = errors.New("workflows: the step got its result already")
)

// Give hands outputs to a step that waits for them, such as an agent step
// whose agent called give_result, and wakes the step with a SignalDone. The
// first give counts. It works from any frontend: the outputs are stored on a
// record of their own, so the leader never overwrites them. For a run that
// keeps no content they stay in the memory of this process, and the run
// fails when it goes on elsewhere.
func (e *Engine) Give(ctx context.Context, runID, stepID string, item int, out node.Values) error {
	r, err := e.o.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if r.Status.Finished() {
		return ErrNotWaiting
	}
	recs, err := e.o.Store.StepRuns(ctx, runID)
	if err != nil {
		return err
	}
	waiting := false
	for _, sr := range recs {
		if sr.StepID != stepID || sr.Item != item {
			continue
		}
		if sr.Attempt == GivenAttempt {
			return ErrGiven
		}
		if sr.Status == workflows.StatusWaiting || sr.Status == workflows.StatusRunning {
			waiting = true
		}
	}
	if !waiting {
		return ErrNotWaiting
	}
	size, err := checkBudget(out)
	if err != nil {
		return err
	}
	if size > ValueBudget {
		return fmt.Errorf("the result is larger than %d KiB", ValueBudget>>10)
	}
	rec := workflows.StepRun{RunID: runID, StepID: stepID, Item: item, Attempt: GivenAttempt, Status: workflows.StatusDone,
		Started: e.now(), Ended: e.now()}
	if keeps(r) {
		rec.Output = encodeValues(out)
	}
	ok, err := e.o.Store.ClaimStep(ctx, rec)
	if err != nil {
		return err
	}
	if !ok {
		return ErrGiven
	}
	if !keeps(r) {
		e.vals.setGiven(runID, stepID, item, out)
	}
	return e.Signal(ctx, runID, stepID, item, node.Signal{Type: node.SignalDone})
}

// given reads the outputs given to a step, or nil when none were.
func (st *runState) given(stepID string, item int) (node.Values, error) {
	recs, err := st.e.o.Store.StepRuns(st.ctx, st.run.ID)
	if err != nil {
		return nil, err
	}
	for _, sr := range recs {
		if sr.StepID != stepID || sr.Item != item || sr.Attempt != GivenAttempt {
			continue
		}
		if st.keep {
			out, _ := decodeValues(sr.Output)
			if out == nil {
				out = node.Values{}
			}
			return out, nil
		}
		if out, ok := st.e.vals.getGiven(st.run.ID, stepID, item); ok {
			return out, nil
		}
		return nil, errDetailsLost
	}
	return nil, nil
}
