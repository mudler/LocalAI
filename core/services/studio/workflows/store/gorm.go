package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/internal/dberr"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
)

// workflowRow is the current version of a workflow. Body is the JSON of the
// whole Workflow; the columns repeat what queries filter and sort on.
// Enabled lives in the column only, since it changes without a version.
type workflowRow struct {
	ID        string `gorm:"primaryKey;size:128"`
	Owner     string `gorm:"index;size:255;not null"`
	Name      string `gorm:"size:255"`
	ProjectID string `gorm:"index;size:128"`
	TriggerID string `gorm:"index;size:128"`
	Enabled   bool   `gorm:"index"`
	Version   int    `gorm:"not null"`
	Body      string
}

func (workflowRow) TableName() string { return "studio_workflows" }

type versionRow struct {
	WorkflowID string `gorm:"primaryKey;size:128"`
	Version    int    `gorm:"primaryKey;autoIncrement:false"`
	Body       string
}

func (versionRow) TableName() string { return "studio_workflow_versions" }

// runRow has a numeric key so that creation order is the key order.
type runRow struct {
	Seq          int64  `gorm:"primaryKey;autoIncrement"`
	ID           string `gorm:"uniqueIndex;size:128;not null"`
	WorkflowID   string `gorm:"index;size:128;not null"`
	Version      int
	Owner        string `gorm:"index;size:255"`
	TriggerRunID string `gorm:"size:128"`
	Status       string `gorm:"index;size:16"`
	StartedBy    string `gorm:"size:255"`
	Trace        string `gorm:"size:128"`
	Hops         int
	Error        string
	Input        string
	Privacy      string `gorm:"size:32"`
	Created      time.Time
	Started      time.Time
	Ended        time.Time `gorm:"index"`
}

func (runRow) TableName() string { return "studio_workflow_runs" }

// stepRow: the unique index on (run, step, item, attempt) is what makes a
// claim happen once across frontends.
type stepRow struct {
	Seq      int64  `gorm:"primaryKey;autoIncrement"`
	RunID    string `gorm:"uniqueIndex:idx_studio_workflow_steps_claim,priority:1;size:128;not null"`
	StepID   string `gorm:"uniqueIndex:idx_studio_workflow_steps_claim,priority:2;size:128;not null"`
	Item     int    `gorm:"uniqueIndex:idx_studio_workflow_steps_claim,priority:3;not null"`
	Attempt  int    `gorm:"uniqueIndex:idx_studio_workflow_steps_claim,priority:4;not null"`
	Status   string `gorm:"index;size:16"`
	Wait     string
	Deadline time.Time `gorm:"index"`
	Input    string
	Output   string
	Skip     string
	Items    int
	Error    string
	ChatID   string `gorm:"index;size:255"`
	Tokens   int
	IdemKey  string `gorm:"size:512"`
	Started  time.Time
	Ended    time.Time
}

func (stepRow) TableName() string { return "studio_workflow_steps" }

type eventRow struct {
	Seq    int64  `gorm:"primaryKey;autoIncrement"`
	RunID  string `gorm:"index;size:128;not null"`
	TS     time.Time
	Type   string `gorm:"size:64"`
	StepID string `gorm:"size:128"`
	Data   string
}

func (eventRow) TableName() string { return "studio_workflow_events" }

type approvalRow struct {
	ID         string `gorm:"primaryKey;size:128"`
	Owner      string `gorm:"index;size:255;not null"`
	RunID      string `gorm:"index;size:128;not null"`
	StepID     string `gorm:"size:128"`
	Item       int
	Kind       string `gorm:"size:16"`
	Payload    string
	Expires    time.Time
	Answer     string `gorm:"index;size:16"`
	AnsweredBy string `gorm:"size:255"`
	Edited     string
	Created    time.Time
	AnsweredAt time.Time
	Stage      string `gorm:"size:16;not null;default:''"`
}

func (approvalRow) TableName() string { return "studio_workflow_approvals" }

type gormStore struct{ db *gorm.DB }

// NewGORM returns a Store on db (SQLite or PostgreSQL) and creates its
// tables.
func NewGORM(db *gorm.DB) (Store, error) {
	if db == nil {
		return nil, errors.New("workflows: nil *gorm.DB")
	}
	if err := db.AutoMigrate(&workflowRow{}, &versionRow{}, &runRow{}, &stepRow{}, &eventRow{}, &approvalRow{}); err != nil {
		return nil, fmt.Errorf("workflows: migrate: %w", err)
	}
	return &gormStore{db: db}, nil
}

func notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

func raw(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}

func decodeWorkflow(body string, enabled bool) (workflows.Workflow, error) {
	var w workflows.Workflow
	if err := json.Unmarshal([]byte(body), &w); err != nil {
		return w, fmt.Errorf("workflows: read stored workflow: %w", err)
	}
	w.Enabled = enabled
	w.Created, w.Updated = utc(w.Created), utc(w.Updated)
	return w, nil
}

func (s *gormStore) SaveWorkflow(ctx context.Context, w workflows.Workflow) (workflows.Workflow, error) {
	next := w
	next.Version = w.Version + 1
	next.Created, next.Updated = utc(w.Created), utc(w.Updated)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if w.Version > 0 {
			var cur workflowRow
			if err := tx.Where("id = ?", w.ID).Take(&cur).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrConflict
				}
				return err
			}
			next.Enabled = cur.Enabled
		}
		body, err := json.Marshal(next)
		if err != nil {
			return err
		}
		row := workflowRow{ID: w.ID, Owner: w.Owner, Name: w.Name, ProjectID: w.ProjectID, TriggerID: w.Start.TriggerID,
			Enabled: next.Enabled, Version: next.Version, Body: string(body)}
		if w.Version == 0 {
			if err := tx.Create(&row).Error; err != nil {
				if dberr.IsUniqueViolation(err) {
					return ErrConflict
				}
				return err
			}
		} else {
			res := tx.Model(&workflowRow{}).Where("id = ? AND version = ?", w.ID, w.Version).
				Select("owner", "name", "project_id", "trigger_id", "version", "body").Updates(&row)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrConflict
			}
		}
		if err := tx.Create(&versionRow{WorkflowID: w.ID, Version: next.Version, Body: string(body)}).Error; err != nil {
			if dberr.IsUniqueViolation(err) {
				return ErrConflict
			}
			return err
		}
		return nil
	})
	if err != nil {
		return workflows.Workflow{}, err
	}
	return next, nil
}

func (s *gormStore) GetWorkflow(ctx context.Context, id string) (workflows.Workflow, error) {
	var r workflowRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&r).Error; err != nil {
		return workflows.Workflow{}, notFound(err)
	}
	return decodeWorkflow(r.Body, r.Enabled)
}

func (s *gormStore) WorkflowVersion(ctx context.Context, id string, version int) (workflows.Workflow, error) {
	db := s.db.WithContext(ctx)
	var cur workflowRow
	if err := db.Select("enabled").Where("id = ?", id).Take(&cur).Error; err != nil {
		return workflows.Workflow{}, notFound(err)
	}
	var v versionRow
	if err := db.Where("workflow_id = ? AND version = ?", id, version).Take(&v).Error; err != nil {
		return workflows.Workflow{}, notFound(err)
	}
	return decodeWorkflow(v.Body, cur.Enabled)
}

func (s *gormStore) listWorkflows(q *gorm.DB) ([]workflows.Workflow, error) {
	var rows []workflowRow
	if err := q.Order("owner, name, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]workflows.Workflow, 0, len(rows))
	for _, r := range rows {
		w, err := decodeWorkflow(r.Body, r.Enabled)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func (s *gormStore) ListWorkflows(ctx context.Context, owner string) ([]workflows.Workflow, error) {
	return s.listWorkflows(s.db.WithContext(ctx).Where("owner = ?", owner))
}

func (s *gormStore) AllWorkflows(ctx context.Context) ([]workflows.Workflow, error) {
	return s.listWorkflows(s.db.WithContext(ctx))
}

func (s *gormStore) SetEnabled(ctx context.Context, id string, on bool) error {
	res := s.db.WithContext(ctx).Model(&workflowRow{}).Where("id = ?", id).Update("enabled", on)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// SQLite and PostgreSQL count a matched row even when the value
		// stays, so zero means the workflow is not there.
		return ErrNotFound
	}
	return nil
}

// dropRuns removes runs with their step runs, events and approvals.
func dropRuns(tx *gorm.DB, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, m := range []any{&stepRow{}, &eventRow{}, &approvalRow{}} {
		if err := tx.Where("run_id IN ?", ids).Delete(m).Error; err != nil {
			return err
		}
	}
	return tx.Where("id IN ?", ids).Delete(&runRow{}).Error
}

func (s *gormStore) DeleteWorkflow(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []string
		if err := tx.Model(&runRow{}).Where("workflow_id = ?", id).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if err := dropRuns(tx, ids); err != nil {
			return err
		}
		if err := tx.Where("workflow_id = ?", id).Delete(&versionRow{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&workflowRow{}).Error
	})
}

func (r runRow) run() workflows.Run {
	return workflows.Run{ID: r.ID, WorkflowID: r.WorkflowID, Version: r.Version, Owner: r.Owner, TriggerRunID: r.TriggerRunID,
		Status: workflows.Status(r.Status), StartedBy: r.StartedBy, Trace: r.Trace, Hops: r.Hops, Error: r.Error,
		Input: raw(r.Input), Privacy: r.Privacy, Created: utc(r.Created), Started: utc(r.Started), Ended: utc(r.Ended)}
}

func (s *gormStore) CreateRun(ctx context.Context, r workflows.Run) error {
	row := runRow{ID: r.ID, WorkflowID: r.WorkflowID, Version: r.Version, Owner: r.Owner, TriggerRunID: r.TriggerRunID,
		Status: string(r.Status), StartedBy: r.StartedBy, Trace: r.Trace, Hops: r.Hops, Error: r.Error,
		Input: string(r.Input), Privacy: r.Privacy, Created: utc(r.Created), Started: utc(r.Started), Ended: utc(r.Ended)}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		if dberr.IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	return nil
}

func (s *gormStore) GetRun(ctx context.Context, id string) (workflows.Run, error) {
	var r runRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&r).Error; err != nil {
		return workflows.Run{}, notFound(err)
	}
	return r.run(), nil
}

func (s *gormStore) UpdateRun(ctx context.Context, r workflows.Run) error {
	res := s.db.WithContext(ctx).Model(&runRow{}).Where("id = ? AND status NOT IN ?", r.ID, finished).
		Updates(map[string]any{"status": string(r.Status), "error": r.Error, "started": utc(r.Started), "ended": utc(r.Ended)})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&runRow{}).Where("id = ?", r.ID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return ErrFinished
}

func (s *gormStore) runs(q *gorm.DB) ([]workflows.Run, error) {
	var rows []runRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return convert(rows, runRow.run), nil
}

func (s *gormStore) ListRuns(ctx context.Context, workflowID string, limit int) ([]workflows.Run, error) {
	q := s.db.WithContext(ctx).Where("workflow_id = ?", workflowID).Order("seq DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	return s.runs(q)
}

func (s *gormStore) RunsWithStatus(ctx context.Context, statuses ...workflows.Status) ([]workflows.Run, error) {
	if len(statuses) == 0 {
		return []workflows.Run{}, nil
	}
	return s.runs(s.db.WithContext(ctx).Where("status IN ?", statusStrings(statuses)).Order("seq"))
}

var finished = []string{string(workflows.StatusDone), string(workflows.StatusFailed), string(workflows.StatusSkipped), string(workflows.StatusStopped)}

func (s *gormStore) PruneRuns(ctx context.Context, workflowID string, keep int, expire time.Time) (int, error) {
	n := 0
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []runRow
		if err := tx.Select("id", "created").Where("workflow_id = ? AND status IN ?", workflowID, finished).
			Order("seq DESC").Find(&rows).Error; err != nil {
			return err
		}
		var drop []string
		for i, r := range rows {
			if (keep > 0 && i >= keep) || (!expire.IsZero() && r.Created.Before(expire)) {
				drop = append(drop, r.ID)
			}
		}
		n = len(drop)
		return dropRuns(tx, drop)
	})
	return n, err
}

func (s *gormStore) ClearDetails(ctx context.Context, workflowID string, endedBefore time.Time) (int, error) {
	n := 0
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		runs := tx.Model(&runRow{}).Select("id").Where("workflow_id = ? AND status IN ? AND ended < ?", workflowID, finished, utc(endedBefore))
		res := tx.Model(&runRow{}).Where("workflow_id = ? AND status IN ? AND ended < ? AND input <> ''", workflowID, finished, utc(endedBefore)).
			Update("input", "")
		if res.Error != nil {
			return res.Error
		}
		n += int(res.RowsAffected)
		res = tx.Model(&stepRow{}).Where("run_id IN (?) AND (input <> '' OR output <> '' OR wait <> '')", runs).
			Updates(map[string]any{"input": "", "output": "", "wait": ""})
		if res.Error != nil {
			return res.Error
		}
		n += int(res.RowsAffected)
		res = tx.Model(&approvalRow{}).Where("run_id IN (?) AND (payload <> '' OR edited <> '')", runs).
			Updates(map[string]any{"payload": "", "edited": ""})
		if res.Error != nil {
			return res.Error
		}
		n += int(res.RowsAffected)
		return nil
	})
	return n, err
}

func (r stepRow) step() workflows.StepRun {
	return workflows.StepRun{RunID: r.RunID, StepID: r.StepID, Item: r.Item, Attempt: r.Attempt, Status: workflows.Status(r.Status),
		Wait: raw(r.Wait), Deadline: utc(r.Deadline), Input: raw(r.Input), Output: raw(r.Output), Skip: decodeSkip(r.Skip), Items: r.Items,
		Error: r.Error, ChatID: r.ChatID, Tokens: r.Tokens, IdemKey: r.IdemKey, Started: utc(r.Started), Ended: utc(r.Ended)}
}

func encodeSkip(skip []string) string {
	if len(skip) == 0 {
		return ""
	}
	raw, _ := json.Marshal(skip)
	return string(raw)
}

func decodeSkip(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	if json.Unmarshal([]byte(s), &out) != nil {
		return nil
	}
	return out
}

func newStepRow(s workflows.StepRun) stepRow {
	return stepRow{RunID: s.RunID, StepID: s.StepID, Item: s.Item, Attempt: s.Attempt, Status: string(s.Status),
		Wait: string(s.Wait), Deadline: utc(s.Deadline), Input: string(s.Input), Output: string(s.Output), Skip: encodeSkip(s.Skip), Items: s.Items, Error: s.Error,
		ChatID: s.ChatID, Tokens: s.Tokens, IdemKey: s.IdemKey, Started: utc(s.Started), Ended: utc(s.Ended)}
}

func (s *gormStore) ClaimStep(ctx context.Context, sr workflows.StepRun) (bool, error) {
	row := newStepRow(sr)
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		if dberr.IsUniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *gormStore) UpdateStep(ctx context.Context, sr workflows.StepRun) error {
	row := newStepRow(sr)
	res := s.db.WithContext(ctx).Model(&stepRow{}).
		Where("run_id = ? AND step_id = ? AND item = ? AND attempt = ?", sr.RunID, sr.StepID, sr.Item, sr.Attempt).
		Select("status", "wait", "deadline", "input", "output", "skip", "items", "error", "chat_id", "tokens", "idem_key", "started", "ended").
		Updates(&row)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *gormStore) steps(q *gorm.DB) ([]workflows.StepRun, error) {
	var rows []stepRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return convert(rows, stepRow.step), nil
}

func (s *gormStore) StepRuns(ctx context.Context, runID string) ([]workflows.StepRun, error) {
	return s.steps(s.db.WithContext(ctx).Where("run_id = ?", runID).Order("seq"))
}

func (r eventRow) event() workflows.RunEvent {
	return workflows.RunEvent{RunID: r.RunID, Seq: r.Seq, TS: utc(r.TS), Type: r.Type, StepID: r.StepID, Data: raw(r.Data)}
}

func (s *gormStore) AppendEvent(ctx context.Context, e workflows.RunEvent) (workflows.RunEvent, error) {
	row := eventRow{RunID: e.RunID, TS: utc(e.TS), Type: e.Type, StepID: e.StepID, Data: string(e.Data)}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return workflows.RunEvent{}, err
	}
	e.Seq, e.TS = row.Seq, row.TS
	e.Data = raw(row.Data)
	return e, nil
}

func (s *gormStore) Events(ctx context.Context, runID string, after int64, limit int) ([]workflows.RunEvent, error) {
	q := s.db.WithContext(ctx).Where("run_id = ? AND seq > ?", runID, after).Order("seq")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []eventRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return convert(rows, eventRow.event), nil
}

// convert turns database rows into domain values.
func convert[R, D any](rows []R, f func(R) D) []D {
	out := make([]D, len(rows))
	for i, r := range rows {
		out[i] = f(r)
	}
	return out
}

func (r approvalRow) approval() workflows.Approval {
	return workflows.Approval{ID: r.ID, Owner: r.Owner, RunID: r.RunID, StepID: r.StepID, Item: r.Item, Kind: r.Kind,
		Payload: raw(r.Payload), Expires: utc(r.Expires), Answer: r.Answer, AnsweredBy: r.AnsweredBy, Edited: raw(r.Edited),
		Created: utc(r.Created), AnsweredAt: utc(r.AnsweredAt), Stage: r.Stage}
}

func (s *gormStore) CreateApproval(ctx context.Context, a workflows.Approval) error {
	row := approvalRow{ID: a.ID, Owner: a.Owner, RunID: a.RunID, StepID: a.StepID, Item: a.Item, Kind: a.Kind,
		Payload: string(a.Payload), Expires: utc(a.Expires), Answer: a.Answer, AnsweredBy: a.AnsweredBy, Edited: string(a.Edited),
		Created: utc(a.Created), AnsweredAt: utc(a.AnsweredAt), Stage: a.Stage}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		if dberr.IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	return nil
}

func (s *gormStore) GetApproval(ctx context.Context, id string) (workflows.Approval, error) {
	var r approvalRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&r).Error; err != nil {
		return workflows.Approval{}, notFound(err)
	}
	return r.approval(), nil
}

func (s *gormStore) AnswerApproval(ctx context.Context, id, answer, by string, edited json.RawMessage, at time.Time) (bool, error) {
	res := s.db.WithContext(ctx).Model(&approvalRow{}).Where("id = ? AND answer = ?", id, "").
		Updates(map[string]any{"answer": answer, "answered_by": by, "edited": string(edited), "answered_at": utc(at)})
	return res.RowsAffected == 1, res.Error
}

func (s *gormStore) RunApprovals(ctx context.Context, runID string) ([]workflows.Approval, error) {
	var rows []approvalRow
	if err := s.db.WithContext(ctx).Where("run_id = ?", runID).Order("created, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return convert(rows, approvalRow.approval), nil
}

func (s *gormStore) AdvanceApproval(ctx context.Context, id, from, to string) (bool, error) {
	res := s.db.WithContext(ctx).Model(&approvalRow{}).Where("id = ? AND stage = ?", id, from).Update("stage", to)
	return res.RowsAffected == 1, res.Error
}

func (s *gormStore) PendingApprovals(ctx context.Context, owner string) ([]workflows.Approval, error) {
	var rows []approvalRow
	if err := s.db.WithContext(ctx).Where("owner = ? AND answer = ?", owner, "").Order("created, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return convert(rows, approvalRow.approval), nil
}

func statusStrings(set []workflows.Status) []string {
	out := make([]string, len(set))
	for i, st := range set {
		out[i] = string(st)
	}
	return out
}
