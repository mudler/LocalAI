package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// jsonStore keeps everything in memory and, with a directory, in the file
// workflows.json, rewritten atomically after every change. One process owns
// the directory: the lock is in-process only, so a cluster uses the GORM
// store.
type jsonStore struct {
	mu   sync.Mutex
	path string // empty: memory only
	d    jsonData
}

type jsonData struct {
	Workflows map[string]workflows.Workflow `json:"workflows"`
	// Versions holds every saved version of a workflow, oldest first.
	Versions  map[string][]workflows.Workflow `json:"versions"`
	Runs      []workflows.Run                 `json:"runs"`  // in creation order
	Steps     []workflows.StepRun             `json:"steps"` // in claim order
	Events    []workflows.RunEvent            `json:"events"`
	Seq       int64                           `json:"seq"`
	Approvals []workflows.Approval            `json:"approvals"` // in creation order
}

// NewJSON returns a Store. With an empty dir it keeps everything in memory.
func NewJSON(dir string) (Store, error) {
	s := &jsonStore{}
	s.d.init()
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s.path = filepath.Join(dir, "workflows.json")
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.d); err != nil {
		return nil, fmt.Errorf("workflows: read %s: %w", s.path, err)
	}
	s.d.init()
	return s, nil
}

func (d *jsonData) init() {
	if d.Workflows == nil {
		d.Workflows = map[string]workflows.Workflow{}
	}
	if d.Versions == nil {
		d.Versions = map[string][]workflows.Workflow{}
	}
}

// clone copies a value through JSON, so the caller and the store never
// share a slice or a json.RawMessage.
func clone[T any](v T) T {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("workflows: copy %T: %v", v, err))
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("workflows: copy %T: %v", v, err))
	}
	return out
}

// change runs f under the lock and saves the file. When the save fails, the
// data goes back to what it was. f must not change the data when it
// returns an error.
func (s *jsonStore) change(f func(d *jsonData) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return f(&s.d)
	}
	before, err := json.Marshal(s.d)
	if err != nil {
		return err
	}
	if err := f(&s.d); err != nil {
		return err
	}
	if err := atomicfile.WriteJSON(s.path, s.d, 0o600); err != nil {
		var old jsonData
		if json.Unmarshal(before, &old) == nil {
			old.init()
			s.d = old
		}
		return err
	}
	return nil
}

func (s *jsonStore) read(f func(d *jsonData) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return f(&s.d)
}

func normWorkflow(w workflows.Workflow) workflows.Workflow {
	w = clone(w)
	w.Created, w.Updated = utc(w.Created), utc(w.Updated)
	return w
}

func (s *jsonStore) SaveWorkflow(_ context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	var out workflows.Workflow
	err := s.change(func(d *jsonData) error {
		cur, had := d.Workflows[w.ID]
		if (had && cur.Version != w.Version) || (!had && w.Version != 0) {
			return ErrConflict
		}
		next := normWorkflow(w)
		next.Version = w.Version + 1
		if had {
			next.Enabled = cur.Enabled
		}
		d.Workflows[w.ID] = next
		d.Versions[w.ID] = append(d.Versions[w.ID], next)
		out = clone(next)
		return nil
	})
	return out, err
}

func (s *jsonStore) GetWorkflow(_ context.Context, id string) (workflows.Workflow, error) {
	var out workflows.Workflow
	err := s.read(func(d *jsonData) error {
		w, ok := d.Workflows[id]
		if !ok {
			return ErrNotFound
		}
		out = clone(w)
		return nil
	})
	return out, err
}

func (s *jsonStore) WorkflowVersion(_ context.Context, id string, version int) (workflows.Workflow, error) {
	var out workflows.Workflow
	err := s.read(func(d *jsonData) error {
		cur, ok := d.Workflows[id]
		if !ok {
			return ErrNotFound
		}
		for _, v := range d.Versions[id] {
			if v.Version == version {
				out = clone(v)
				out.Enabled = cur.Enabled
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}

func sortWorkflows(ws []workflows.Workflow) {
	sort.Slice(ws, func(i, j int) bool {
		a, b := ws[i], ws[j]
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
}

func (s *jsonStore) list(owner string, all bool) []workflows.Workflow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workflows.Workflow{}
	for _, w := range s.d.Workflows {
		if all || w.Owner == owner {
			out = append(out, clone(w))
		}
	}
	sortWorkflows(out)
	return out
}

func (s *jsonStore) ListWorkflows(_ context.Context, owner string) ([]workflows.Workflow, error) {
	return s.list(owner, false), nil
}

func (s *jsonStore) AllWorkflows(_ context.Context) ([]workflows.Workflow, error) {
	return s.list("", true), nil
}

func (s *jsonStore) SetEnabled(_ context.Context, id string, on bool) error {
	return s.change(func(d *jsonData) error {
		w, ok := d.Workflows[id]
		if !ok {
			return ErrNotFound
		}
		w.Enabled = on
		d.Workflows[id] = w
		return nil
	})
}

func (s *jsonStore) DeleteWorkflow(_ context.Context, id string) error {
	return s.change(func(d *jsonData) error {
		delete(d.Workflows, id)
		delete(d.Versions, id)
		runs := map[string]bool{}
		d.Runs = slices.DeleteFunc(d.Runs, func(r workflows.Run) bool {
			if r.WorkflowID == id {
				runs[r.ID] = true
				return true
			}
			return false
		})
		d.dropRuns(runs)
		return nil
	})
}

// dropRuns removes the step runs, events and approvals of the runs.
func (d *jsonData) dropRuns(runs map[string]bool) {
	d.Steps = slices.DeleteFunc(d.Steps, func(s workflows.StepRun) bool { return runs[s.RunID] })
	d.Events = slices.DeleteFunc(d.Events, func(e workflows.RunEvent) bool { return runs[e.RunID] })
	d.Approvals = slices.DeleteFunc(d.Approvals, func(a workflows.Approval) bool { return runs[a.RunID] })
}

func normRun(r workflows.Run) workflows.Run {
	r = clone(r)
	r.Created, r.Started, r.Ended = utc(r.Created), utc(r.Started), utc(r.Ended)
	return r
}

func (s *jsonStore) CreateRun(_ context.Context, r workflows.Run) error {
	return s.change(func(d *jsonData) error {
		if slices.ContainsFunc(d.Runs, func(o workflows.Run) bool { return o.ID == r.ID }) {
			return ErrDuplicate
		}
		d.Runs = append(d.Runs, normRun(r))
		return nil
	})
}

func (s *jsonStore) GetRun(_ context.Context, id string) (workflows.Run, error) {
	var out workflows.Run
	err := s.read(func(d *jsonData) error {
		i := slices.IndexFunc(d.Runs, func(r workflows.Run) bool { return r.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		out = clone(d.Runs[i])
		return nil
	})
	return out, err
}

func (s *jsonStore) UpdateRun(_ context.Context, r workflows.Run) error {
	return s.change(func(d *jsonData) error {
		i := slices.IndexFunc(d.Runs, func(o workflows.Run) bool { return o.ID == r.ID })
		if i < 0 {
			return ErrNotFound
		}
		r = normRun(r)
		cur := &d.Runs[i]
		if cur.Status.Finished() {
			return ErrFinished
		}
		cur.Status, cur.Error, cur.Started, cur.Ended = r.Status, r.Error, r.Started, r.Ended
		return nil
	})
}

func (s *jsonStore) ListRuns(_ context.Context, workflowID string, limit int) ([]workflows.Run, error) {
	out := []workflows.Run{}
	err := s.read(func(d *jsonData) error {
		for i := len(d.Runs) - 1; i >= 0; i-- {
			if d.Runs[i].WorkflowID == workflowID {
				out = append(out, clone(d.Runs[i]))
				if limit > 0 && len(out) == limit {
					break
				}
			}
		}
		return nil
	})
	return out, err
}

func (s *jsonStore) RunsWithStatus(_ context.Context, statuses ...workflows.Status) ([]workflows.Run, error) {
	out := []workflows.Run{}
	err := s.read(func(d *jsonData) error {
		for _, r := range d.Runs {
			if hasStatus(r.Status, statuses) {
				out = append(out, clone(r))
			}
		}
		return nil
	})
	return out, err
}

func (s *jsonStore) PruneRuns(_ context.Context, workflowID string, keep int, expire time.Time) (int, error) {
	n := 0
	err := s.change(func(d *jsonData) error {
		drop := map[string]bool{}
		finished := 0
		for i := len(d.Runs) - 1; i >= 0; i-- {
			r := d.Runs[i]
			if r.WorkflowID != workflowID || !r.Status.Finished() {
				continue
			}
			finished++
			if (keep > 0 && finished > keep) || (!expire.IsZero() && r.Created.Before(expire)) {
				drop[r.ID] = true
			}
		}
		if len(drop) == 0 {
			return nil
		}
		d.Runs = slices.DeleteFunc(d.Runs, func(r workflows.Run) bool { return drop[r.ID] })
		d.dropRuns(drop)
		n = len(drop)
		return nil
	})
	return n, err
}

func (s *jsonStore) ClearDetails(_ context.Context, workflowID string, endedBefore time.Time) (int, error) {
	n := 0
	err := s.change(func(d *jsonData) error {
		runs := map[string]bool{}
		for i := range d.Runs {
			r := &d.Runs[i]
			if r.WorkflowID != workflowID || !r.Status.Finished() || !r.Ended.Before(endedBefore) {
				continue
			}
			runs[r.ID] = true
			if len(r.Input) > 0 {
				r.Input = nil
				n++
			}
		}
		for i := range d.Steps {
			sr := &d.Steps[i]
			if runs[sr.RunID] && (len(sr.Input) > 0 || len(sr.Output) > 0 || len(sr.Wait) > 0) {
				sr.Input, sr.Output, sr.Wait = nil, nil, nil
				n++
			}
		}
		for i := range d.Approvals {
			a := &d.Approvals[i]
			if runs[a.RunID] && (len(a.Payload) > 0 || len(a.Edited) > 0) {
				a.Payload, a.Edited = nil, nil
				n++
			}
		}
		return nil
	})
	return n, err
}

func sameStep(a, b workflows.StepRun) bool {
	return a.RunID == b.RunID && a.StepID == b.StepID && a.Item == b.Item && a.Attempt == b.Attempt
}

func normStep(s workflows.StepRun) workflows.StepRun {
	s = clone(s)
	s.Deadline, s.Started, s.Ended = utc(s.Deadline), utc(s.Started), utc(s.Ended)
	return s
}

func (s *jsonStore) ClaimStep(_ context.Context, sr workflows.StepRun) (bool, error) {
	claimed := false
	err := s.change(func(d *jsonData) error {
		if slices.ContainsFunc(d.Steps, func(o workflows.StepRun) bool { return sameStep(o, sr) }) {
			return nil
		}
		d.Steps = append(d.Steps, normStep(sr))
		claimed = true
		return nil
	})
	return claimed, err
}

func (s *jsonStore) UpdateStep(_ context.Context, sr workflows.StepRun) error {
	return s.change(func(d *jsonData) error {
		i := slices.IndexFunc(d.Steps, func(o workflows.StepRun) bool { return sameStep(o, sr) })
		if i < 0 {
			return ErrNotFound
		}
		d.Steps[i] = normStep(sr)
		return nil
	})
}

func (s *jsonStore) StepRuns(_ context.Context, runID string) ([]workflows.StepRun, error) {
	out := []workflows.StepRun{}
	err := s.read(func(d *jsonData) error {
		for _, sr := range d.Steps {
			if sr.RunID == runID {
				out = append(out, clone(sr))
			}
		}
		return nil
	})
	return out, err
}

func (s *jsonStore) AppendEvent(_ context.Context, e workflows.RunEvent) (workflows.RunEvent, error) {
	err := s.change(func(d *jsonData) error {
		d.Seq++
		e = clone(e)
		e.Seq, e.TS = d.Seq, utc(e.TS)
		d.Events = append(d.Events, e)
		return nil
	})
	return e, err
}

func (s *jsonStore) Events(_ context.Context, runID string, after int64, limit int) ([]workflows.RunEvent, error) {
	out := []workflows.RunEvent{}
	err := s.read(func(d *jsonData) error {
		for _, e := range d.Events {
			if e.RunID == runID && e.Seq > after {
				out = append(out, clone(e))
				if limit > 0 && len(out) == limit {
					break
				}
			}
		}
		return nil
	})
	return out, err
}

func normApproval(a workflows.Approval) workflows.Approval {
	a = clone(a)
	a.Expires, a.Created, a.AnsweredAt = utc(a.Expires), utc(a.Created), utc(a.AnsweredAt)
	return a
}

func (s *jsonStore) CreateApproval(_ context.Context, a workflows.Approval) error {
	return s.change(func(d *jsonData) error {
		if slices.ContainsFunc(d.Approvals, func(o workflows.Approval) bool { return o.ID == a.ID }) {
			return ErrDuplicate
		}
		d.Approvals = append(d.Approvals, normApproval(a))
		return nil
	})
}

func (s *jsonStore) GetApproval(_ context.Context, id string) (workflows.Approval, error) {
	var out workflows.Approval
	err := s.read(func(d *jsonData) error {
		i := slices.IndexFunc(d.Approvals, func(a workflows.Approval) bool { return a.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		out = clone(d.Approvals[i])
		return nil
	})
	return out, err
}

func (s *jsonStore) AnswerApproval(_ context.Context, id, answer, by string, edited json.RawMessage, at time.Time) (bool, error) {
	done := false
	err := s.change(func(d *jsonData) error {
		i := slices.IndexFunc(d.Approvals, func(a workflows.Approval) bool { return a.ID == id })
		if i < 0 || d.Approvals[i].Answer != "" {
			return nil
		}
		a := &d.Approvals[i]
		a.Answer, a.AnsweredBy, a.AnsweredAt = answer, by, utc(at)
		a.Edited = append(json.RawMessage(nil), edited...)
		done = true
		return nil
	})
	return done, err
}

func (s *jsonStore) RunApprovals(_ context.Context, runID string) ([]workflows.Approval, error) {
	out := []workflows.Approval{}
	err := s.read(func(d *jsonData) error {
		for _, a := range d.Approvals {
			if a.RunID == runID {
				out = append(out, clone(a))
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, err
}

func (s *jsonStore) AdvanceApproval(_ context.Context, id, from, to string) (bool, error) {
	done := false
	err := s.change(func(d *jsonData) error {
		i := slices.IndexFunc(d.Approvals, func(a workflows.Approval) bool { return a.ID == id })
		if i < 0 || d.Approvals[i].Stage != from {
			return nil
		}
		d.Approvals[i].Stage = to
		done = true
		return nil
	})
	return done, err
}

func (s *jsonStore) PendingApprovals(_ context.Context, owner string) ([]workflows.Approval, error) {
	out := []workflows.Approval{}
	err := s.read(func(d *jsonData) error {
		for _, a := range d.Approvals {
			if a.Owner == owner && a.Answer == "" {
				out = append(out, clone(a))
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return strings.Compare(out[i].ID, out[j].ID) < 0
	})
	return out, err
}
