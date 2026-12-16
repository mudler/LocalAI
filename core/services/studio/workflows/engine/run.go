package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// Errors of a run, as Run.Error says them.
const (
	ReasonInterrupted = "interrupted: the version of the workflow it started with is gone"
	ReasonDetailsLost = "interrupted: the run keeps no details, so it cannot go on after a restart or on another server"
	ReasonNoAnswer    = "nobody answered in time"
	ReasonRejected    = "rejected"
)

// errDetailsLost is the error of a read of a value that a run keeping no
// details holds in the memory of another process, or held before a
// restart. The run fails with ReasonDetailsLost.
var errDetailsLost = errors.New(ReasonDetailsLost)

// Pass makes one pass as the leader: it applies the results of the steps
// that ended, starts the queued runs, moves every running and waiting run
// on, and clears old run details when that is due. Run calls it at each
// tick; a test calls it directly.
func (e *Engine) Pass(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed() {
		return ErrClosed
	}
	t := e.term
	if t == nil {
		t = newTerm()
		e.term = t
	}
	results := t.take()
	byRun := map[string][]result{}
	for _, r := range results {
		byRun[r.key.run] = append(byRun[r.key.run], r)
	}
	runs, err := e.o.Store.RunsWithStatus(ctx, workflows.StatusQueued, workflows.StatusRunning, workflows.StatusWaiting)
	if err != nil {
		t.putBack(results)
		return err
	}
	active := map[string]bool{}
	for _, r := range runs {
		active[r.ID] = true
		if e.o.Lead != nil && !e.o.Lead(ctx) {
			// Leadership ended during the pass: leave the rest to the new
			// leader, so two frontends do not move one run at once.
			t.putBack(byRun[r.ID])
			delete(byRun, r.ID)
			continue
		}
		if err := e.advance(ctx, t, r, byRun[r.ID]); err != nil {
			xlog.Warn("workflows: move a run on", "run", r.ID, "error", err)
		}
		delete(byRun, r.ID)
	}
	for runID, rs := range byRun {
		if err := e.applyStray(ctx, t, runID, rs); err != nil {
			xlog.Warn("workflows: record a step of an ended run", "run", runID, "error", err)
		}
	}
	t.cancelExcept(active)
	if now := e.now(); now.Sub(e.lastSweep) >= e.o.SweepEvery {
		if err := e.Sweep(ctx); err != nil {
			xlog.Warn("workflows: clear old run details", "error", err)
		} else {
			e.lastSweep = now
		}
	}
	return nil
}

// runState is one run as one pass sees it.
type runState struct {
	e   *Engine
	t   *term
	ctx context.Context
	now time.Time

	run  workflows.Run
	p    *plan
	keep bool

	recs  map[string]*workflows.StepRun
	atts  map[string]map[int][]*workflows.StepRun
	count int // attempts claimed
	size  int // bytes of the outputs given
	event node.Values

	// failure is the error of the first step that failed: no new step
	// starts, and the run fails once nothing runs.
	failure  string
	finished bool
	// Seen by the walk: work that waits for a person or a signal, and
	// retries that wait for their time.
	waiting, retries int
}

func (e *Engine) planFor(ctx context.Context, t *term, r workflows.Run) (*plan, error) {
	k := planKey{r.WorkflowID, r.Version}
	if p := t.plans[k]; p != nil {
		return p, nil
	}
	w, err := e.o.Store.WorkflowVersion(ctx, r.WorkflowID, r.Version)
	if err != nil {
		return nil, err
	}
	p, ps := build(e.o.Kinds, w, e.checkEnv(w))
	if p == nil {
		return nil, &ProblemsError{Problems: ps}
	}
	t.plans[k] = p
	return p, nil
}

func (e *Engine) advance(ctx context.Context, t *term, r workflows.Run, results []result) error {
	st := &runState{e: e, t: t, ctx: ctx, now: e.now(), run: r, keep: keeps(r),
		recs: map[string]*workflows.StepRun{}, atts: map[string]map[int][]*workflows.StepRun{}}
	p, err := e.planFor(ctx, t, r)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, ErrProblems) {
			for _, res := range results {
				t.done(res.key)
			}
			return st.finish(workflows.StatusFailed, ReasonInterrupted)
		}
		t.putBack(results)
		return err
	}
	st.p = p
	if err := st.load(); err != nil {
		t.putBack(results)
		return err
	}
	for i, res := range results {
		if err := st.apply(res); err != nil {
			t.putBack(results[i:])
			return err
		}
	}
	if r.Status == workflows.StatusQueued {
		st.run.Status, st.run.Started = workflows.StatusRunning, st.now
		if err := st.updateRun(st.run); err != nil || st.finished {
			return err
		}
		e.emit(ctx, r.ID, EventRunStarted, "", EventData{})
	}
	if !st.keep {
		ev, ok := e.vals.getEvent(r.ID)
		if !ok {
			return st.finish(workflows.StatusFailed, ReasonDetailsLost)
		}
		st.event = ev
	} else if ev, ok := decodeValues(r.Input); ok {
		st.event = ev
	} else {
		st.event = node.Values{}
	}
	if over, err := st.overTime(); err != nil {
		return err
	} else if over != "" {
		return st.finish(workflows.StatusFailed, over)
	}
	if err := st.readSignals(); err != nil {
		return err
	}
	if err := st.walk(); err != nil || st.finished {
		return err
	}
	return st.settle()
}

func (st *runState) load() error {
	recs, err := st.e.o.Store.StepRuns(st.ctx, st.run.ID)
	if err != nil {
		return err
	}
	for i := range recs {
		sr := &recs[i]
		if sr.Item == workflows.StepRecord {
			st.recs[sr.StepID] = sr
			continue
		}
		if sr.Attempt == GivenAttempt {
			continue // outputs given from outside, read by tryResume
		}
		st.count++
		m := st.atts[sr.StepID]
		if m == nil {
			m = map[int][]*workflows.StepRun{}
			st.atts[sr.StepID] = m
		}
		m[sr.Item] = append(m[sr.Item], sr)
		if sr.Status == workflows.StatusDone {
			if st.keep {
				st.size += len(sr.Output)
			} else if out, ok := st.e.vals.get(st.run.ID, sr.StepID, sr.Item, true); ok {
				n, _ := checkBudget(out)
				st.size += n
			}
		}
	}
	for _, m := range st.atts {
		for _, list := range m {
			sort.Slice(list, func(i, j int) bool { return list[i].Attempt < list[j].Attempt })
		}
	}
	for _, sr := range st.recs {
		if sr.Status == workflows.StatusFailed && st.failure == "" {
			st.failure = fmt.Sprintf("the step %q failed: %s", sr.StepID, sr.Error)
		}
	}
	return nil
}

func (st *runState) last(step string, item int) *workflows.StepRun {
	list := st.atts[step][item]
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

func (st *runState) find(k attemptKey) *workflows.StepRun {
	for _, sr := range st.atts[k.step][k.item] {
		if sr.Attempt == k.attempt {
			return sr
		}
	}
	return nil
}

func (st *runState) update(sr *workflows.StepRun) error {
	return st.e.o.Store.UpdateStep(st.ctx, *sr)
}

func (st *runState) emit(typ, step string, d EventData) {
	st.e.emit(st.ctx, st.run.ID, typ, step, d)
}
