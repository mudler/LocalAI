package handover

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Store keeps handover jobs. A Store is safe for concurrent use, also from
// several processes for the GORM store. A Job that a Store takes or returns
// shares no memory with what it keeps.
type Store interface {
	// Add stores a new job. It refuses with ErrLimit when the conversation
	// (Route, or ParentChat when Route is zero) has limit unfinished jobs, and
	// with ErrCodeTaken when an unfinished job of the owner has Code; an empty
	// Code is not checked. The check and the insert are one step, also across
	// frontends.
	Add(ctx context.Context, j Job, limit int) error
	// Get returns ErrNotFound for an unknown ID.
	Get(ctx context.Context, id string) (Job, error)
	// ByWorker returns the job that the worker chat works on, or ErrNotFound.
	ByWorker(ctx context.Context, owner, workerChat string) (Job, error)
	// Update changes a job in one atomic step: change gets the current job and
	// edits it. An error from change leaves the job as it was and is returned.
	// The ID, owner, parent chat, route and code do not change. ErrNotFound
	// for an unknown ID.
	Update(ctx context.Context, id string, change func(*Job) error) (Job, error)
	// ListRoute returns the jobs of one conversation, oldest first.
	ListRoute(ctx context.Context, owner string, r Route) ([]Job, error)
	// ListParent returns the jobs started from a chat, oldest first.
	ListParent(ctx context.Context, owner, chatID string) ([]Job, error)
	// Working returns every job that is not final or has a notice not yet
	// sent, of every owner, oldest first.
	Working(ctx context.Context) ([]Job, error)
	// Prune removes the jobs that are over, have every notice sent and ended
	// before the time given.
	Prune(ctx context.Context, before time.Time) error
	// Delete removes a job. It is not an error when it does not exist.
	Delete(ctx context.Context, id string) error
}

// working reports whether the server still has something to do for j.
func (j Job) working() bool {
	if !j.State.Final() {
		return true
	}
	for _, n := range j.Notices {
		if n.Sent.IsZero() {
			return true
		}
	}
	return false
}

// keepIdentity restores what the limit and the code check of Add rest on.
func keepIdentity(next *Job, cur Job) {
	next.ID, next.Owner, next.ParentChat, next.Route, next.Code = cur.ID, cur.Owner, cur.ParentChat, cur.Route, cur.Code
}

func decode(raw []byte) (Job, error) {
	var j Job
	if err := json.Unmarshal(raw, &j); err != nil {
		return Job{}, fmt.Errorf("handover: decode job: %w", err)
	}
	return j, nil
}

// checkRevive refuses a change that moves a job that is over back to a state
// that is not: a late call of a worker must not bring it to life.
func checkRevive(cur, next Job) error {
	if cur.State.Final() && !next.State.Final() {
		return ErrOver
	}
	return nil
}
