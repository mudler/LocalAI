package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// walk goes over the steps in order: it skips or starts the steps whose
// lines are resolved, moves approvals and items on, and ends the steps
// whose items all ended.
func (st *runState) walk() error {
	for _, id := range st.p.order {
		if st.finished {
			return nil
		}
		sr := st.recs[id]
		var err error
		switch {
		case sr == nil:
			if st.failure != "" {
				continue
			}
			ready, taken := st.ready(id)
			switch {
			case !ready:
			case !taken:
				err = st.skipStep(id)
			default:
				err = st.startStep(id)
			}
		case sr.Status == workflows.StatusWaiting:
			err = st.gate(id)
		case sr.Status == workflows.StatusRunning:
			err = st.items(id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ready tells whether every line into the step is resolved (its source
// ended), and whether any of them is taken (its source is done and did not
// skip the field it leaves from). A step with no line in is ready at once.
func (st *runState) ready(id string) (ready, taken bool) {
	links := st.p.steps[id].links
	if len(links) == 0 {
		return true, true
	}
	for _, l := range links {
		src := st.recs[l.From]
		if src == nil || !src.Status.Finished() {
			return false, false
		}
	}
	closed := map[string]bool{}
	for _, l := range links {
		if st.closed(l.From, closed) {
			// A gate before the step said no: the step does not run, even
			// when its other lines are taken, so a Filter fails closed.
			return true, false
		}
	}
	for _, l := range links {
		src := st.recs[l.From]
		if src.Status == workflows.StatusDone && !skipped(src.Skip, l.Field) {
			taken = true
		}
	}
	return true, taken
}

// closed tells whether the step id is a gate that said no, or comes after
// one: it ended done but gave none of its outputs (a Filter whose
// conditions did not hold, Paths that took no path, an agent whose call was
// rejected), or it was skipped for a line from such a step. A path of a
// Paths step that is not taken does not close the steps after it, so
// exclusive paths still meet. memo holds the answers of one check.
func (st *runState) closed(id string, memo map[string]bool) bool {
	if c, ok := memo[id]; ok {
		return c
	}
	memo[id] = false // the graph has no loop; this only stops a bad store
	sr, sp := st.recs[id], st.p.steps[id]
	c := false
	switch {
	case sr == nil || sp == nil:
	case sr.Status == workflows.StatusDone:
		c = gaveNothing(sp, sr)
	case sr.Status == workflows.StatusSkipped:
		for _, l := range sp.links {
			if st.closed(l.From, memo) {
				c = true
				break
			}
		}
	}
	memo[id] = c
	return c
}

// gaveNothing: a step that has outputs ended without any of them. A step
// whose approval was rejected and that took its "If rejected" output gave
// that output.
func gaveNothing(sp *stepPlan, sr *workflows.StepRun) bool {
	if len(sp.kindOut) == 0 || sr.Error == ReasonRejected {
		return false
	}
	for _, f := range sp.kindOut {
		if !skipped(sr.Skip, f.Path) {
			return false
		}
	}
	return true
}

func skipped(skip []string, field string) bool {
	if field == "" {
		return false
	}
	for _, s := range skip {
		if field == s || strings.HasPrefix(field, s+".") {
			return true
		}
	}
	return false
}

func (st *runState) claimRecord(sr *workflows.StepRun) (bool, error) {
	ok, err := st.e.o.Store.ClaimStep(st.ctx, *sr)
	if err != nil || !ok {
		return false, err
	}
	st.recs[sr.StepID] = sr
	return true, nil
}

func (st *runState) skipStep(id string) error {
	sr := &workflows.StepRun{RunID: st.run.ID, StepID: id, Item: workflows.StepRecord, Status: workflows.StatusSkipped, Started: st.now, Ended: st.now}
	if ok, err := st.claimRecord(sr); err != nil || !ok {
		return err
	}
	st.emit(EventStepSkipped, id, EventData{})
	return nil
}

func (st *runState) failStep(sr *workflows.StepRun, msg string, claim bool) error {
	sr.Status, sr.Error, sr.Ended, sr.Deadline = workflows.StatusFailed, msg, st.now, time.Time{}
	if claim {
		if ok, err := st.claimRecord(sr); err != nil || !ok {
			return err
		}
	} else if err := st.update(sr); err != nil {
		return err
	}
	if st.failure == "" {
		st.failure = fmt.Sprintf("the step %q failed: %s", sr.StepID, msg)
	}
	st.emit(EventStepFailed, sr.StepID, EventData{Error: msg})
	return nil
}

// inputs gathers the inputs of a step from the lines that are taken.
func (st *runState) inputs(id string) (node.Values, error) {
	in := node.Values{}
	from := map[string]string{}
	for _, l := range st.p.steps[id].links {
		if l.Field == "" {
			continue
		}
		src := st.recs[l.From]
		if src == nil || src.Status != workflows.StatusDone || skipped(src.Skip, l.Field) {
			continue
		}
		out, err := st.output(src)
		if err != nil {
			return nil, err
		}
		v, ok := pick(out, l.Field)
		if !ok {
			continue
		}
		if prev, dup := from[l.Input]; dup {
			return nil, fmt.Errorf("the input %q got a value from both %q and %q", l.Input, prev, l.From)
		}
		from[l.Input] = l.From
		in[l.Input] = v
	}
	return in, nil
}

// output reads the outputs of a step record or an attempt.
func (st *runState) output(sr *workflows.StepRun) (node.Values, error) {
	if st.keep {
		if out, ok := decodeValues(sr.Output); ok {
			return out, nil
		}
		return node.Values{}, nil
	}
	if out, ok := st.e.vals.get(st.run.ID, sr.StepID, sr.Item, true); ok {
		return out, nil
	}
	return nil, errDetailsLost
}

// stepInputs reads the inputs of a step record.
func (st *runState) stepInputs(sr *workflows.StepRun) (node.Values, error) {
	if st.keep {
		if in, ok := decodeValues(sr.Input); ok {
			return in, nil
		}
		return node.Values{}, nil
	}
	if in, ok := st.e.vals.get(st.run.ID, sr.StepID, workflows.StepRecord, false); ok {
		return in, nil
	}
	return nil, errDetailsLost
}

// itemCount reads the list of a for-each step from its inputs.
func itemCount(sp *stepPlan, in node.Values) (n, total int, err error) {
	if !sp.each() {
		return 1, 1, nil
	}
	v := in[sp.step.Each.Field]
	if v == nil {
		return 0, 0, nil
	}
	list, ok := v.([]any)
	if !ok {
		return 0, 0, fmt.Errorf("the input %q is not a list", sp.step.Each.Field)
	}
	limit := sp.step.Each.Cap
	if limit <= 0 || limit > EachCap {
		limit = EachCap
	}
	return min(len(list), limit), len(list), nil
}

func (st *runState) setStepInputs(sr *workflows.StepRun, in node.Values) {
	if st.keep {
		sr.Input = encodeValues(in)
		return
	}
	sr.Input = nil
	st.e.vals.set(st.run.ID, sr.StepID, workflows.StepRecord, in, nil)
}

// startStep makes the record of a step: with its approval when it must
// ask, otherwise running its items.
func (st *runState) startStep(id string) error {
	sp := st.p.steps[id]
	sr := &workflows.StepRun{RunID: st.run.ID, StepID: id, Item: workflows.StepRecord, Status: workflows.StatusRunning, Started: st.now}
	if sp.cfg == nil {
		return st.failStep(sr, fmt.Sprintf("the kind of step %q is not available: %v", sp.step.Kind, sp.loadErr), true)
	}
	in, err := st.inputs(id)
	if err != nil {
		if errors.Is(err, errDetailsLost) {
			return st.finish(workflows.StatusFailed, ReasonDetailsLost)
		}
		return st.failStep(sr, err.Error(), true)
	}
	n, total, err := itemCount(sp, in)
	if err != nil {
		return st.failStep(sr, err.Error(), true)
	}
	if sp.each() {
		sr.Items = n
	}
	st.setStepInputs(sr, in)

	d := st.e.policy.Decide(st.ctx, Subject{Owner: st.run.Owner, WorkflowID: st.run.WorkflowID, StepID: id, Kind: sp.step.Kind,
		Effects: sp.effects, Asks: sp.step.Ask != nil})
	// A kind that holds its own calls asks at each call, not here; its Ask
	// settings apply to those calls.
	ask := d.Ask && !sp.effects.HoldsCalls
	var apID string
	var expires time.Time
	if ask {
		a := sp.step.Ask
		if a == nil {
			a = &workflows.Ask{}
		}
		wait := a.Wait
		if wait <= 0 {
			wait = DefaultAskWait
		}
		expires = st.now.Add(wait)
		apID = approvalID(st.run.ID, id)
		payload := map[string]any{"items": n, "who": AskWho(a)}
		if st.keep {
			payload["inputs"] = in
		}
		raw, _ := json.Marshal(payload)
		ap := workflows.Approval{ID: apID, Owner: st.run.Owner, RunID: st.run.ID, StepID: id, Kind: workflows.ApprovalStep,
			Payload: raw, Expires: expires, Created: st.now}
		switch err := st.e.o.Store.CreateApproval(st.ctx, ap); {
		case err == nil:
			st.e.approval(st.ctx, ap)
		case !errors.Is(err, store.ErrDuplicate):
			return err
		}
		data, _ := json.Marshal(approvalWait{Approval: apID})
		w, _ := json.Marshal(node.Wait{Reason: WaitApproval, Until: expires, Data: data})
		sr.Status, sr.Wait, sr.Deadline = workflows.StatusWaiting, w, expires
	}
	if ok, err := st.claimRecord(sr); err != nil || !ok {
		return err
	}
	switch {
	case d.Skipped:
		// The switch is an administrator's choice that removes a person from
		// the loop, so each step it lets through is also in the server log.
		xlog.Warn("workflows: a step runs without approval", "run", st.run.ID, "step", id, "owner", st.run.Owner, "reason", d.Reason)
		st.emit(EventApprovalSkipped, id, EventData{Reason: d.Reason})
	}
	if total > n {
		st.emit(EventItemsCapped, id, EventData{Total: total, Cap: n})
	}
	if ask {
		st.emit(EventApprovalAsked, id, EventData{Approval: apID, Until: expires, Reason: d.Reason})
		st.waiting++
		return nil
	}
	return st.items(id)
}

// gate moves on a step that waits for its approval.
func (st *runState) gate(id string) error {
	sr := st.recs[id]
	apID := approvalOf(*sr)
	if apID == "" {
		return st.failStep(sr, "the step waits for an approval that does not exist", false)
	}
	a, err := st.approval(apID)
	if errors.Is(err, store.ErrNotFound) {
		return st.failStep(sr, "the step waits for an approval that does not exist", false)
	}
	if err != nil {
		return err
	}
	if a.Answer == "" {
		if sr.Deadline.IsZero() || st.now.Before(sr.Deadline) {
			st.waiting++
			return nil
		}
		ok, err := st.e.closeApproval(st.ctx, a, workflows.AnswerTimedOut, "", nil, st.now)
		if err != nil {
			return err
		}
		if !ok {
			st.waiting++ // someone answered just now: the next pass reads it
			return nil
		}
		a.Answer, a.AnsweredAt = workflows.AnswerTimedOut, st.now
		st.t.approvals[apID] = a
	}
	ask := st.p.steps[id].step.Ask
	if ask == nil {
		ask = &workflows.Ask{}
	}
	switch a.Answer {
	case workflows.AnswerApproved:
		if ask.CanEdit && len(a.Edited) > 0 {
			if ed, ok := decodeValues(a.Edited); ok {
				n, total, err := itemCount(st.p.steps[id], ed)
				if err != nil {
					return st.failStep(sr, err.Error(), false)
				}
				if st.p.steps[id].each() {
					sr.Items = n
				}
				st.setStepInputs(sr, ed)
				if total > n {
					st.emit(EventItemsCapped, id, EventData{Total: total, Cap: n})
				}
			}
		}
		sr.Status, sr.Deadline = workflows.StatusRunning, time.Time{}
		if err := st.update(sr); err != nil {
			return err
		}
		return st.items(id)
	case workflows.AnswerRejected:
		sr.Ended, sr.Deadline = st.now, time.Time{}
		if ask.OnRejectOutput == "" {
			sr.Status, sr.Error = workflows.StatusSkipped, ReasonRejected
			if err := st.update(sr); err != nil {
				return err
			}
			st.emit(EventStepSkipped, id, EventData{Reason: ReasonRejected})
			return nil
		}
		in, err := st.stepInputs(sr)
		if err != nil {
			return st.finish(workflows.StatusFailed, ReasonDetailsLost)
		}
		out := node.Values{ask.OnRejectOutput: map[string]any(in)}
		sr.Status, sr.Error = workflows.StatusDone, ReasonRejected
		sr.Skip = nil
		for _, f := range st.p.steps[id].kindOut {
			sr.Skip = append(sr.Skip, f.Path)
		}
		if st.keep {
			sr.Output = encodeValues(out)
		} else {
			st.e.vals.set(st.run.ID, id, workflows.StepRecord, nil, out)
		}
		if err := st.update(sr); err != nil {
			return err
		}
		st.emit(EventStepDone, id, EventData{Reason: ReasonRejected})
		return nil
	default: // timed out, or closed
		st.emit(EventApprovalTimedOut, id, EventData{Approval: apID})
		sr.Ended, sr.Deadline, sr.Error = st.now, time.Time{}, ReasonNoAnswer
		if ask.IfNoAnswer == workflows.IfNoAnswerStop {
			sr.Status = workflows.StatusStopped
			if err := st.update(sr); err != nil {
				return err
			}
			return st.finish(workflows.StatusStopped, fmt.Sprintf("nobody approved the step %q in time", id))
		}
		sr.Status = workflows.StatusSkipped
		if err := st.update(sr); err != nil {
			return err
		}
		st.emit(EventStepSkipped, id, EventData{Reason: ReasonNoAnswer})
		return nil
	}
}
