package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// items moves on the items of a running step: it recovers attempts that a
// former leader ran, resumes waits that are due or signalled, starts items
// and retries within the limits, and ends the step when its items ended.
func (st *runState) items(id string) error {
	sp := st.p.steps[id]
	sr := st.recs[id]
	n := 1
	if sp.each() {
		n = sr.Items
	}
	stopOnFail := sp.each() && sp.step.Each.OnFail != workflows.OnFailContinue
	perStep := n
	if sp.each() {
		perStep = max(sp.step.Each.Parallel, 1)
	}

	// Recover the attempts that no goroutine of this term runs.
	for i := 0; i < n; i++ {
		last := st.last(id, i)
		if last != nil && last.Status == workflows.StatusRunning &&
			!st.t.running(attemptKey{st.run.ID, id, i, last.Attempt}) {
			if err := st.fail(sp, last, fmt.Errorf("%w: the server stopped while the step ran", node.ErrUnclear), false); err != nil {
				return err
			}
		}
	}

	failed := false
	for i := 0; i < n; i++ {
		if last := st.last(id, i); last != nil && last.Status == workflows.StatusFailed && last.Deadline.IsZero() {
			failed = true
		}
	}
	halt := st.failure != "" || (stopOnFail && failed)

	open := 0
	for i := 0; i < n; i++ {
		if st.finished {
			return nil
		}
		last := st.last(id, i)
		switch {
		case last == nil:
			if halt {
				continue
			}
			open++
			if err := st.tryStart(sp, i, 1, perStep); err != nil {
				return err
			}
		case last.Status == workflows.StatusRunning:
			open++
		case last.Status == workflows.StatusWaiting:
			if halt {
				continue
			}
			open++
			if err := st.tryResume(sp, last, perStep); err != nil {
				return err
			}
		case last.Status == workflows.StatusFailed && !last.Deadline.IsZero():
			if halt {
				continue
			}
			open++
			if st.now.Before(last.Deadline) {
				st.retries++
				continue
			}
			if err := st.tryStart(sp, i, last.Attempt+1, perStep); err != nil {
				return err
			}
		}
	}
	if st.finished || open > 0 {
		return nil
	}
	if halt {
		// Nothing more of this step starts: stop what waits for a person, a
		// signal or a retry.
		for i := 0; i < n; i++ {
			last := st.last(id, i)
			if last == nil {
				continue
			}
			if last.Status == workflows.StatusWaiting || (last.Status == workflows.StatusFailed && !last.Deadline.IsZero()) {
				last.Status, last.Deadline, last.Ended = workflows.StatusStopped, time.Time{}, st.now
				if err := st.update(last); err != nil {
					return err
				}
			}
		}
		if !(stopOnFail && failed) {
			return nil // the run fails for another step; the run's end stops this one
		}
	}
	return st.endStep(sp, sr, n, stopOnFail)
}

// tryStart claims and starts an attempt when the limits let it.
func (st *runState) tryStart(sp *stepPlan, item, attempt, perStep int) error {
	runN, stepN := st.t.count(st.run.ID, sp.step.ID)
	if runN >= st.maxParallel() || stepN >= perStep {
		if attempt > 1 {
			st.retries++
		}
		return nil
	}
	if st.count >= st.maxSteps() {
		return st.finish(workflows.StatusFailed, fmt.Sprintf("the run reached its limit of %d steps", st.maxSteps()))
	}
	rec := st.recs[sp.step.ID]
	in, err := st.stepInputs(rec)
	if err != nil {
		return st.finish(workflows.StatusFailed, ReasonDetailsLost)
	}
	if sp.each() {
		in = copyValues(in)
		list, _ := in[sp.step.Each.Field].([]any)
		if item < len(list) {
			if list[item] == nil {
				// An earlier step left this item out: a Filter or Paths step
				// that did not take it, or an item that failed. It does not
				// run, so a rejected item never reaches a step that acts.
				return st.skipItem(sp, item, attempt)
			}
			in[sp.step.Each.Field] = list[item]
		}
	}
	sr := &workflows.StepRun{RunID: st.run.ID, StepID: sp.step.ID, Item: item, Attempt: attempt, Status: workflows.StatusRunning,
		IdemKey: IdemKey(st.run.ID, sp.step.ID, item), Started: st.now}
	if st.keep {
		sr.Input = encodeValues(in)
	} else {
		st.e.vals.set(st.run.ID, sp.step.ID, item, in, nil)
	}
	ok, err := st.e.o.Store.ClaimStep(st.ctx, *sr)
	if err != nil || !ok {
		return err
	}
	st.count++
	if prev := st.last(sp.step.ID, item); prev != nil && !prev.Deadline.IsZero() {
		// The retry is taken: the failed try is final now.
		prev.Deadline = time.Time{}
		if err := st.update(prev); err != nil {
			return err
		}
	}
	m := st.atts[sp.step.ID]
	if m == nil {
		m = map[int][]*workflows.StepRun{}
		st.atts[sp.step.ID] = m
	}
	m[item] = append(m[item], sr)
	st.emit(EventStepStarted, sp.step.ID, EventData{Item: itemPtr(item), Attempt: attempt})
	st.launch(sp, sr, func(ctx context.Context, env node.Env) (node.Result, error) {
		return sp.cfg.Run(ctx, env, in)
	})
	return nil
}

// skipItem records an item of a for-each step that does not run.
func (st *runState) skipItem(sp *stepPlan, item, attempt int) error {
	sr := &workflows.StepRun{RunID: st.run.ID, StepID: sp.step.ID, Item: item, Attempt: attempt, Status: workflows.StatusSkipped,
		Started: st.now, Ended: st.now}
	ok, err := st.e.o.Store.ClaimStep(st.ctx, *sr)
	if err != nil || !ok {
		return err
	}
	m := st.atts[sp.step.ID]
	if m == nil {
		m = map[int][]*workflows.StepRun{}
		st.atts[sp.step.ID] = m
	}
	m[item] = append(m[item], sr)
	st.emit(EventStepSkipped, sp.step.ID, EventData{Item: itemPtr(item)})
	return nil
}

// tryResume resumes a waiting attempt whose deadline passed, or that got a
// signal.
func (st *runState) tryResume(sp *stepPlan, sr *workflows.StepRun, perStep int) error {
	var sig node.Signal
	switch {
	case !sr.Deadline.IsZero() && !st.now.Before(sr.Deadline):
		sig = node.Signal{Type: node.SignalTimeout}
	default:
		s, ok := st.takeSignal(sr.StepID, sr.Item)
		if !ok {
			st.waiting++
			return nil
		}
		runN, stepN := st.t.count(st.run.ID, sp.step.ID)
		if runN >= st.maxParallel() || stepN >= perStep {
			st.t.signals[st.run.ID] = append([]pendingSignal{s}, st.t.signals[st.run.ID]...)
			st.retries++
			return nil
		}
		sig = s.sig
		st.emit(EventSignalUsed, sr.StepID, EventData{Item: itemPtr(sr.Item), Seq: s.seq})
	}
	// Outputs given from outside go with any signal, also a timeout that
	// came before the signal of the give was read.
	out, err := st.given(sr.StepID, sr.Item)
	if errors.Is(err, errDetailsLost) {
		return st.finish(workflows.StatusFailed, ReasonDetailsLost)
	} else if err != nil {
		return err
	}
	sig.Out = out
	var w node.Wait
	if err := json.Unmarshal(sr.Wait, &w); err != nil {
		return st.fail(sp, sr, fmt.Errorf("the step's wait cannot be read: %w", err), true)
	}
	sr.Status, sr.Deadline = workflows.StatusRunning, time.Time{}
	if err := st.update(sr); err != nil {
		return err
	}
	st.emit(EventStepResumed, sr.StepID, EventData{Item: itemPtr(sr.Item), Attempt: sr.Attempt, Reason: sig.Type})
	st.launch(sp, sr, func(ctx context.Context, env node.Env) (node.Result, error) {
		return sp.cfg.Resume(ctx, env, w, sig)
	})
	return nil
}

// launch runs one call of a kind in a goroutine of the term, within the
// step's time limit and with the run's privacy level. The pass applies its
// result.
func (st *runState) launch(sp *stepPlan, sr *workflows.StepRun, call func(context.Context, node.Env) (node.Result, error)) {
	t, e := st.t, st.e
	limit := sp.step.TimeLimit
	if limit <= 0 {
		limit = DefaultStepTimeLimit
	}
	ctx, cancel := context.WithTimeout(privacy.WithLevel(contract.WithEventChain(t.ctx, ChainOf(st.run)), levelOf(st.run)), limit)
	key := attemptKey{st.run.ID, sr.StepID, sr.Item, sr.Attempt}
	env := e.env(st.p.wf, st.run, sr.StepID, sr.Item, st.event)
	t.add(key, cancel)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer cancel()
		res, err := safeCall(ctx, env, call)
		if err != nil && ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = fmt.Errorf("%w: the step took longer than its time limit of %s", node.ErrUnclear, limit)
			} else {
				err = errStopped
			}
		}
		t.push(result{key: key, res: res, err: err})
		e.Notify()
	}()
}

func safeCall(ctx context.Context, env node.Env, call func(context.Context, node.Env) (node.Result, error)) (res node.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = node.Result{}, fmt.Errorf("the step failed: %v", r)
		}
	}()
	return call(ctx, env)
}

// endStep writes the end of a step from its items: one item's outputs, or
// for a for-each step a list per output, with null for an item that gave
// nothing.
func (st *runState) endStep(sp *stepPlan, sr *workflows.StepRun, n int, stopOnFail bool) error {
	if !sp.each() {
		last := st.last(sp.step.ID, 0)
		if last == nil {
			return nil
		}
		switch last.Status {
		case workflows.StatusDone:
			out, err := st.output(last)
			if err != nil {
				return st.finish(workflows.StatusFailed, ReasonDetailsLost)
			}
			return st.doneStep(sr, out, last.Skip)
		case workflows.StatusFailed:
			return st.failStep(sr, last.Error, false)
		default:
			sr.Status, sr.Ended, sr.Error = last.Status, st.now, last.Error
			if err := st.update(sr); err != nil {
				return err
			}
			if sr.Status == workflows.StatusStopped {
				st.emit(EventStepStopped, sr.StepID, EventData{})
			} else {
				st.emit(EventStepSkipped, sr.StepID, EventData{})
			}
			return nil
		}
	}
	lists := map[string][]any{}
	gave := map[string]bool{}
	for _, f := range sp.kindOut {
		lists[f.Path] = make([]any, 0, n)
	}
	failures, firstErr := 0, ""
	for i := 0; i < n; i++ {
		last := st.last(sp.step.ID, i)
		var out node.Values
		if last != nil && last.Status == workflows.StatusDone {
			o, err := st.output(last)
			if err != nil {
				return st.finish(workflows.StatusFailed, ReasonDetailsLost)
			}
			out = o
		} else if last != nil && last.Status == workflows.StatusFailed {
			failures++
			if firstErr == "" {
				firstErr = last.Error
			}
		}
		for _, f := range sp.kindOut {
			v, ok := out[f.Path]
			if ok {
				gave[f.Path] = true
			}
			lists[f.Path] = append(lists[f.Path], v)
		}
	}
	if failures > 0 && (stopOnFail || failures == n) {
		return st.failStep(sr, fmt.Sprintf("%d of %d items failed: %s", failures, n, firstErr), false)
	}
	out := node.Values{}
	var skip []string
	// An empty list gives empty lists, except from a gate: no item passed it.
	gate := sp.cfg != nil && sp.cfg.Info().Gate
	for _, f := range sp.kindOut {
		if (n > 0 || gate) && !gave[f.Path] {
			skip = append(skip, f.Path)
			continue
		}
		out[f.Path] = lists[f.Path]
	}
	if failures > 0 {
		sr.Error = fmt.Sprintf("%d of %d items failed: %s", failures, n, firstErr)
	}
	return st.doneStep(sr, out, skip)
}

func (st *runState) doneStep(sr *workflows.StepRun, out node.Values, skip []string) error {
	sr.Status, sr.Ended, sr.Skip = workflows.StatusDone, st.now, skip
	if st.keep {
		sr.Output = encodeValues(out)
	} else {
		st.e.vals.set(st.run.ID, sr.StepID, workflows.StepRecord, nil, out)
	}
	if err := st.update(sr); err != nil {
		return err
	}
	st.emit(EventStepDone, sr.StepID, EventData{})
	return nil
}
