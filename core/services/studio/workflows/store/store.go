// Package store keeps workflows and their runs: NewJSON (a file under a
// data directory, or memory) and NewGORM (SQLite or PostgreSQL), the same
// split as the trigger stores. storetest.RunStoreSuite checks both.
//
// The writes that frontends can race on are decided by the store, so they
// hold across a cluster: a workflow is saved by compare and set on its
// Version, a step run is claimed once per (run, step, item, attempt), and
// an approval is answered once.
//
// The store keeps what it is given. Whether the content of a run may be
// kept (privacy levels, the workflow's KeepDetails) is decided before a
// write, by the caller.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
)

var (
	// ErrNotFound is returned for a workflow, run, step run or approval that
	// does not exist.
	ErrNotFound = errors.New("workflows: not found")
	// ErrConflict is returned by SaveWorkflow when the stored Version is not
	// the one the caller read.
	ErrConflict = errors.New("workflows: the workflow changed since it was read")
	// ErrDuplicate is returned when the ID of a new run or approval is taken.
	ErrDuplicate = errors.New("workflows: the id is taken")
	// ErrFinished is returned by UpdateRun for a run that has finished: the
	// end of a run is final, so a stop by hand and the end the leader writes
	// cannot overwrite each other.
	ErrFinished = errors.New("workflows: the run has finished")
)

// Store keeps workflows, their versions, runs, step runs, run events and
// approvals. A Store is safe for concurrent use.
type Store interface {
	// SaveWorkflow stores w as its next version, while the stored version is
	// w.Version (0 for a new workflow), and returns it with the new Version.
	// It keeps every version, so a run can load the one it started with. It
	// returns ErrConflict when the version does not match.
	SaveWorkflow(ctx context.Context, w workflows.Workflow) (workflows.Workflow, error)
	// GetWorkflow returns the current version.
	GetWorkflow(ctx context.Context, id string) (workflows.Workflow, error)
	// WorkflowVersion returns a stored version. Enabled is the current one.
	WorkflowVersion(ctx context.Context, id string, version int) (workflows.Workflow, error)
	// ListWorkflows returns the workflows of one owner, sorted by name and ID.
	ListWorkflows(ctx context.Context, owner string) ([]workflows.Workflow, error)
	// AllWorkflows returns every workflow, sorted by owner, name and ID.
	AllWorkflows(ctx context.Context) ([]workflows.Workflow, error)
	// SetEnabled turns a workflow on or off without a new version.
	SetEnabled(ctx context.Context, id string, on bool) error
	// DeleteWorkflow removes a workflow with its versions, runs, step runs,
	// events and approvals. It is not an error when it does not exist.
	DeleteWorkflow(ctx context.Context, id string) error

	// CreateRun stores a new run; ErrDuplicate when the ID is taken.
	CreateRun(ctx context.Context, r workflows.Run) error
	GetRun(ctx context.Context, id string) (workflows.Run, error)
	// UpdateRun replaces Status, Error, Started and Ended of the run with
	// the ID of r, while the stored run has not finished. It returns
	// ErrFinished, and changes nothing, when it has.
	UpdateRun(ctx context.Context, r workflows.Run) error
	// ListRuns returns the runs of a workflow, newest first, at most limit
	// (zero or less: all).
	ListRuns(ctx context.Context, workflowID string, limit int) ([]workflows.Run, error)
	// RunsWithStatus returns every run with one of the statuses, oldest
	// first. The engine reads the running and waiting runs after a restart.
	RunsWithStatus(ctx context.Context, statuses ...workflows.Status) ([]workflows.Run, error)
	// PruneRuns removes the finished runs of a workflow beyond the keep
	// newest, and every finished run created before expire (zero: no age
	// limit), with their step runs, events and approvals. It returns how
	// many runs it removed.
	PruneRuns(ctx context.Context, workflowID string, keep int, expire time.Time) (int, error)
	// ClearDetails removes the content of the finished runs of a workflow
	// that ended before endedBefore: the run's Input, the Input, Output and
	// Wait of its step runs, and the Payload and Edited of its approvals.
	// The metadata (statuses, times, errors, Skip, events) stays. It returns
	// how many records it changed, so a second call returns zero.
	ClearDetails(ctx context.Context, workflowID string, endedBefore time.Time) (int, error)

	// ClaimStep stores a new step run. It returns false, and stores nothing,
	// when one with the same run, step, item and attempt exists. Two
	// concurrent claims of the same key return true once.
	ClaimStep(ctx context.Context, s workflows.StepRun) (bool, error)
	// UpdateStep replaces the step run with the key of s.
	UpdateStep(ctx context.Context, s workflows.StepRun) error
	// StepRuns returns the step runs of a run in claim order.
	StepRuns(ctx context.Context, runID string) ([]workflows.StepRun, error)

	// AppendEvent stores an event and returns it with its Seq, which is
	// greater than that of every event stored before it.
	AppendEvent(ctx context.Context, e workflows.RunEvent) (workflows.RunEvent, error)
	// Events returns the events of a run with a Seq after after, in Seq
	// order, at most limit (zero or less: all).
	Events(ctx context.Context, runID string, after int64, limit int) ([]workflows.RunEvent, error)

	// CreateApproval stores a new approval; ErrDuplicate when the ID is taken.
	CreateApproval(ctx context.Context, a workflows.Approval) error
	GetApproval(ctx context.Context, id string) (workflows.Approval, error)
	// AnswerApproval sets the answer while nobody has answered, and reports
	// whether it did: with several approvers, the first answer counts.
	AnswerApproval(ctx context.Context, id, answer, by string, edited json.RawMessage, at time.Time) (bool, error)
	// PendingApprovals returns the approvals of an owner with no answer,
	// oldest first.
	PendingApprovals(ctx context.Context, owner string) ([]workflows.Approval, error)
	// RunApprovals returns the approvals of a run, answered or not, oldest
	// first.
	RunApprovals(ctx context.Context, runID string) ([]workflows.Approval, error)
	// AdvanceApproval moves the stage of an approval from one value to
	// another, and reports whether it did: two frontends never both move it.
	AdvanceApproval(ctx context.Context, id, from, to string) (bool, error)
}

func utc(t time.Time) time.Time {
	// PostgreSQL can return even the zero instant with a non-UTC location.
	return t.UTC()
}

func hasStatus(s workflows.Status, set []workflows.Status) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}
