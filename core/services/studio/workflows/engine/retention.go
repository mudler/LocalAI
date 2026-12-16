package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Sweep clears the details of the finished runs of every workflow once
// they are older than its KeepDetails (zero: at once), and removes the
// metadata of the runs beyond KeepRuns or older than KeepRunsFor. The
// leader runs it every SweepEvery.
func (e *Engine) Sweep(ctx context.Context) error {
	ws, err := e.o.Store.AllWorkflows(ctx)
	if err != nil {
		return err
	}
	now := e.now()
	var errs []error
	for _, w := range ws {
		keep := w.KeepDetails
		if !validKeep(keep) || keep < 0 {
			keep = 0
		}
		if _, err := e.o.Store.ClearDetails(ctx, w.ID, now.Add(-keep)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.ID, err))
			continue
		}
		if _, err := e.o.Store.PruneRuns(ctx, w.ID, KeepRuns, now.Add(-KeepRunsFor)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.ID, err))
		}
	}
	return errors.Join(errs...)
}

// TestStep runs the test run of one step on in: a kind that changes
// nothing outside the run runs as usual, any other gives what it would do
// (node.Tester), and a kind with neither returns node.ErrNoTest. It writes
// nothing: no run, no record, no event. The step's own problems refuse the
// test (*ProblemsError).
func (e *Engine) TestStep(ctx context.Context, w workflows.Workflow, stepID string, in node.Values) (node.Result, error) {
	var step *workflows.Step
	for i := range w.Steps {
		if w.Steps[i].ID == stepID {
			step = &w.Steps[i]
		}
	}
	if step == nil {
		return node.Result{}, fmt.Errorf("workflows: the workflow has no step %q", stepID)
	}
	cfg, err := e.o.Kinds.Load(step.Kind, step.ConfigVersion, step.Config)
	if err != nil {
		return node.Result{}, err
	}
	run := workflows.Run{ID: "test", WorkflowID: w.ID, Owner: w.Owner}
	if in == nil {
		in = node.Values{}
	}
	env := e.env(w, run, stepID, 0, in)
	if ps := cfg.Validate(env); len(ps) > 0 {
		out := make([]Problem, len(ps))
		for i, p := range ps {
			out[i] = Problem{Step: stepID, Problem: p}
		}
		return node.Result{}, &ProblemsError{Problems: out}
	}
	limit := step.TimeLimit
	if limit <= 0 {
		limit = DefaultStepTimeLimit
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return cfg.Test(ctx, env, in)
}

// TestInputs gives inputs to test a step with: the inputs the step had in
// the newest run that kept them, or else the examples of its in fields.
func (e *Engine) TestInputs(ctx context.Context, w workflows.Workflow, stepID string) (node.Values, error) {
	runs, err := e.o.Store.ListRuns(ctx, w.ID, 20)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		recs, err := e.o.Store.StepRuns(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, sr := range recs {
			if sr.StepID == stepID && sr.Item == workflows.StepRecord {
				if in, ok := decodeValues(sr.Input); ok {
					return in, nil
				}
			}
		}
	}
	in := node.Values{}
	for _, s := range w.Steps {
		if s.ID != stepID {
			continue
		}
		cfg, err := e.o.Kinds.Load(s.Kind, s.ConfigVersion, s.Config)
		if err != nil {
			return nil, err
		}
		ports, _ := cfg.Ports(e.checkEnv(w))
		for _, f := range ports {
			if f.Example != nil {
				in[f.Path] = f.Example
			}
		}
	}
	return in, nil
}
