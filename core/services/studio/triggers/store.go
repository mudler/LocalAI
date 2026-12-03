package triggers

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned by a Store for a trigger or run that does not exist.
var ErrNotFound = errors.New("triggers: not found")

// ErrDuplicate is returned by PutTrigger for a reminder whose watch already
// has another reminder for the same thing.
var ErrDuplicate = errors.New("triggers: the watch has a reminder for this thing")

// ErrConflict is returned by PutTrigger for a reminder that changed in the
// store since the caller read it (its Reminder.Rev is not the stored one).
// The caller reads it again and applies its change on top.
var ErrConflict = errors.New("triggers: the reminder changed since it was read")

// Retention says which finished runs Store.PruneRuns removes. A run that is
// queued or running is never removed.
type Retention struct {
	// Keep is the number of newest finished runs (by claim order) that are
	// kept. Zero or less sets no count limit.
	Keep int
	// Protect keeps every finished run that is due at or after this time, even
	// beyond Keep. The daily limit counts the runs of the current day, so those
	// must stay. The zero time protects nothing.
	Protect time.Time
	// Expire removes every finished run that is due before this time, whatever
	// Keep and Protect say. The zero time sets no age limit.
	Expire time.Time
}

// protects tells whether a finished run due at due stays beyond Keep.
func (p Retention) protects(due time.Time) bool {
	return !p.Protect.IsZero() && !due.Before(p.Protect)
}

// expires tells whether a finished run due at due is removed for its age.
func (p Retention) expires(due time.Time) bool {
	return !p.Expire.IsZero() && due.Before(p.Expire)
}

// Store keeps triggers, runs and the state of a Runner. A Store is safe for
// concurrent use. triggerstest.RunStoreSuite checks every method.
type Store interface {
	// PutTrigger creates the trigger or replaces the one with the same ID.
	PutTrigger(ctx context.Context, t Trigger) error
	// SetOutcome sets Outcome and OutcomeAt of the trigger id to to and at,
	// only while its Outcome is from, and reports whether it did. It is the
	// one write that decides an answer to a change record: two frontends that
	// answer the same record at once get true once.
	SetOutcome(ctx context.Context, id, from, to string, at time.Time) (bool, error)
	// DeleteTrigger removes the trigger with its runs and its last due time.
	// It is not an error when the trigger does not exist.
	DeleteTrigger(ctx context.Context, id string) error
	// GetTrigger returns ErrNotFound for an unknown ID.
	GetTrigger(ctx context.Context, id string) (Trigger, error)
	// ListTriggers returns the triggers of one owner, sorted by name and then ID.
	ListTriggers(ctx context.Context, owner string) ([]Trigger, error)
	// EnabledTriggers returns every enabled trigger of every owner, sorted by ID.
	EnabledTriggers(ctx context.Context) ([]Trigger, error)
	// AllTriggers returns every trigger of every owner, sorted by owner, name
	// and ID. It is for the administrator's view and for migrations.
	AllTriggers(ctx context.Context) ([]Trigger, error)
	// ReminderByKey returns the reminder of a watch for a thing, or
	// ErrNotFound. PutTrigger refuses a second reminder of the same watch and
	// key with ErrDuplicate, and a reminder whose Reminder.Rev is not the
	// stored one with ErrConflict; it stores the reminder with the next Rev.
	ReminderByKey(ctx context.Context, parentID, key string) (Trigger, error)
	// Reminders returns the reminders of a watch, sorted by ID.
	Reminders(ctx context.Context, parentID string) ([]Trigger, error)

	// Claim stores a new run. It returns false, and stores nothing, when a run
	// with the same TriggerID and DueKey exists, whatever its ID. It returns an
	// error, and stores nothing, when only the ID is taken.
	// Two concurrent calls with the same key return true once.
	Claim(ctx context.Context, r Run) (bool, error)
	// AppendRunPayload merges payload into the Payload of the run with the ID,
	// as MergePayload does with keep. It does so only while the run is queued
	// and returns ErrNotFound for an unknown run or one that is not queued.
	// When hops is above the run's Hops, the run takes hops and trace: a run
	// counts the longest chain of reactions among its events, so a loop of
	// automations cannot go on through a run that counts fewer.
	AppendRunPayload(ctx context.Context, runID, payload string, keep int, trace string, hops int) error
	// ClearRunPayload empties the Payload of the run with the ID, whatever
	// its status: a run that handed its data to a workflow keeps none. It
	// returns ErrNotFound for an unknown ID.
	ClearRunPayload(ctx context.Context, runID string) error
	// GetRun returns ErrNotFound for an unknown ID.
	GetRun(ctx context.Context, id string) (Run, error)
	// SetRunStatus replaces Status, Reason, ChatID, Started and Ended of the
	// run with the ID of r. It returns ErrNotFound for an unknown ID.
	SetRunStatus(ctx context.Context, r Run) error
	// ListRuns returns the runs of a trigger, newest claim first, at most limit.
	// A limit of zero or less returns every run.
	ListRuns(ctx context.Context, triggerID string, limit int) ([]Run, error)
	// PruneRuns removes finished runs of a trigger as p says and returns how
	// many it removed. A run that is queued or running stays. The unique claim
	// of a removed run is gone too, so retention bounds how far back a due
	// time or file version is remembered.
	PruneRuns(ctx context.Context, triggerID string, p Retention) (int, error)
	// RunningRuns returns every run with the status running, oldest claim first.
	RunningRuns(ctx context.Context) ([]Run, error)
	// QueuedRuns returns every run with the status queued, oldest claim first.
	QueuedRuns(ctx context.Context) ([]Run, error)
	// RunByKey returns the run of a trigger that holds the DueKey, or
	// ErrNotFound.
	RunByKey(ctx context.Context, triggerID, dueKey string) (Run, error)
	// RunByChat returns the run that started the chat, or ErrNotFound.
	RunByChat(ctx context.Context, chatID string) (Run, error)
	// LastStarted returns the newest Started time of the runs of a trigger, or
	// the zero time when none started.
	LastStarted(ctx context.Context, triggerID string) (time.Time, error)
	// CountRunsSince counts the runs of a trigger whose Due is not before since
	// and whose status is not skipped or handled.
	CountRunsSince(ctx context.Context, triggerID string, since time.Time) (int, error)
	// CountHandledSince counts the rows of a trigger with status handled (the
	// reminder changes of a watch) whose Due is not before since.
	CountHandledSince(ctx context.Context, triggerID string, since time.Time) (int, error)

	// Cursor returns the revision of the workspace change feed that the Runner
	// has handled, and false when none was saved.
	Cursor(ctx context.Context) (rev int64, ok bool, err error)
	SetCursor(ctx context.Context, rev int64) error
	// LastDue returns the last due time that a schedule trigger has handled,
	// or the zero time.
	LastDue(ctx context.Context, triggerID string) (time.Time, error)
	SetLastDue(ctx context.Context, triggerID string, t time.Time) error

	// EventCursors returns the state of every polled source of watched
	// events, sorted by Key.
	EventCursors(ctx context.Context) ([]EventCursor, error)
	// PutEventCursor creates or replaces the state with the same Key.
	PutEventCursor(ctx context.Context, c EventCursor) error
	// DeleteEventCursor removes a state; a missing one is not an error.
	DeleteEventCursor(ctx context.Context, key string) error
}
