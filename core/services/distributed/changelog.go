package distributed

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ChangeState is the state of a change in the change log.
type ChangeState string

const (
	ChangeRunning   ChangeState = "running"
	ChangePaused    ChangeState = "paused"
	ChangeCompleted ChangeState = "completed"
	ChangeFailed    ChangeState = "failed"
	ChangeCancelled ChangeState = "cancelled"
)

// ChangeKeyInterrupted is the error key of a change whose server stopped
// before it ended. The true end, when it still arrives, replaces it.
const ChangeKeyInterrupted = "interrupted"

const changeInterruptedText = "the server stopped before this ended"

// finishedChangeStates are the states of a change that is over.
var finishedChangeStates = []ChangeState{ChangeCompleted, ChangeFailed, ChangeCancelled}

// ChangeRecord is one install, removal or update of a model, a backend, an
// add-on or a plugin: what was done, by whom, and to which version. What the
// server does not know stays empty.
type ChangeRecord struct {
	ID string `gorm:"primaryKey;size:36" json:"id"`
	// JobID is the operation of /api/operations that does the change. A
	// resumed install gets a new one and stays the same record.
	JobID string `gorm:"uniqueIndex;size:64" json:"job_id"`
	// Kind is model, backend, addon or plugin; Action is install, remove or
	// upgrade.
	Kind   string `gorm:"size:16" json:"kind"`
	Action string `gorm:"size:16" json:"action"`
	// Element is what was asked for (a gallery id, a URI); Name is what a
	// person reads.
	Element string      `gorm:"size:512" json:"element"`
	Name    string      `gorm:"size:512" json:"name"`
	NodeID  string      `gorm:"size:64" json:"node_id,omitempty"`
	State   ChangeState `gorm:"size:16;index" json:"state"`
	From    string      `gorm:"column:from_version;size:255" json:"from,omitempty"`
	To      string      `gorm:"column:to_version;size:255" json:"to,omitempty"`
	// Source is how the change was asked for (galleryop.Source), empty when it
	// is not known. UserID is the account it was asked with; for an add-on
	// that asked, its ID.
	Source      string `gorm:"size:16" json:"source,omitempty"`
	UserID      string `gorm:"size:255" json:"user_id,omitempty"`
	Error       string `gorm:"type:text" json:"error,omitempty"`
	ErrorKey    string `gorm:"size:64" json:"error_key,omitempty"`
	RolledBack  bool   `json:"rolled_back,omitempty"`
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
	// Warnings is a JSON list of strings.
	Warnings string `gorm:"type:text" json:"warnings,omitempty"`
	// InRun is a change that an upgrade run did; the run keeps it too.
	InRun     bool `gorm:"index" json:"in_run,omitempty"`
	WasPaused bool `json:"was_paused,omitempty"`
	// Imported is an install from a URL or a config, which no gallery has.
	Imported bool `json:"imported,omitempty"`
	// Progress, CurrentBytes and TotalBytes say how far a paused install got.
	Progress     float64 `json:"progress,omitempty"`
	CurrentBytes int64   `json:"current_bytes,omitempty"`
	TotalBytes   int64   `json:"total_bytes,omitempty"`
	// Request is what a paused install needs to go on. It can hold URLs, so
	// it never leaves the server and is dropped once the change goes on or is
	// over.
	Request    string     `gorm:"type:text" json:"-"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `gorm:"index" json:"finished_at,omitempty"`
	// BeatAt is when the frontend that runs the change last said so.
	BeatAt time.Time `json:"-"`
}

func (ChangeRecord) TableName() string { return "change_log" }

// ChangeEnd is how a change ended.
type ChangeEnd struct {
	State       ChangeState
	Name        string // the name the work found; empty keeps the one asked for
	To          string
	Error       string
	ErrorKey    string
	RolledBack  bool
	Unconfirmed bool
	Warnings    string
}

// ChangePause is how far an install got when it was paused.
type ChangePause struct {
	Progress     float64
	CurrentBytes int64
	TotalBytes   int64
	Request      string
}

// ErrChangeNotPaused is returned when a change to resume or drop is not
// paused (any more), or cannot go on.
var ErrChangeNotPaused = errors.New("this install is not paused")

// ChangeLogStore keeps the change log, on SQLite (one server) or PostgreSQL
// (cluster).
//
// Distributed mode: shared state. Every frontend reads and writes the rows;
// each change of state is one conditional statement, so of two frontends that
// act on the same change one wins.
type ChangeLogStore struct {
	db *gorm.DB
}

// NewChangeLogStore creates the store and migrates its table.
func NewChangeLogStore(db *gorm.DB) (*ChangeLogStore, error) {
	if err := db.AutoMigrate(&ChangeRecord{}); err != nil {
		return nil, fmt.Errorf("migrating change_log: %w", err)
	}
	return &ChangeLogStore{db: db}, nil
}

// Add stores a change. A job that is stored already is left as it is.
func (s *ChangeLogStore) Add(recs ...ChangeRecord) error {
	if len(recs) == 0 {
		return nil
	}
	now := time.Now()
	for i := range recs {
		recs[i].BeatAt = now
		if recs[i].StartedAt.IsZero() {
			recs[i].StartedAt = now
		}
	}
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&recs, 100).Error
}

// SetVersions records the versions of a job that are known; an empty one is
// left as it is.
func (s *ChangeLogStore) SetVersions(jobID, from, to string) error {
	set := map[string]any{}
	if from != "" {
		set["from_version"] = from
	}
	if to != "" {
		set["to_version"] = to
	}
	if len(set) == 0 {
		return nil
	}
	return s.db.Model(&ChangeRecord{}).Where("job_id = ?", jobID).Updates(set).Error
}

// SetVersionsOfRunning is SetVersions for the change of that kind and name
// that runs now. It reports whether there is one.
func (s *ChangeLogStore) SetVersionsOfRunning(kind, name, from, to string) (bool, error) {
	res := s.db.Model(&ChangeRecord{}).Where("kind = ? AND name = ? AND state = ?", kind, name, ChangeRunning).
		Updates(map[string]any{"from_version": from, "to_version": to})
	return res.RowsAffected > 0, res.Error
}

// Finish ends a running change. A change that is paused or over keeps its
// state, except one that was only presumed interrupted.
func (s *ChangeLogStore) Finish(jobID string, end ChangeEnd) error {
	set := map[string]any{
		"state": end.State, "error": end.Error, "error_key": end.ErrorKey, "rolled_back": end.RolledBack,
		"unconfirmed": end.Unconfirmed, "warnings": end.Warnings, "request": "", "finished_at": time.Now(),
	}
	if end.Name != "" {
		set["name"] = end.Name
	}
	if end.To != "" {
		set["to_version"] = end.To
	}
	return s.db.Model(&ChangeRecord{}).
		Where("job_id = ? AND (state = ? OR (state = ? AND error_key = ?))", jobID, ChangeRunning, ChangeFailed, ChangeKeyInterrupted).
		Updates(set).Error
}

// Remove deletes the running change of a job that did nothing.
func (s *ChangeLogStore) Remove(jobID string) error {
	return s.db.Where("job_id = ? AND state = ?", jobID, ChangeRunning).Delete(&ChangeRecord{}).Error
}

// Pause marks a running install as paused. The frontend that runs the install
// knows its request; another one that took the click does not, so a second
// call fills in what the first one left empty.
func (s *ChangeLogStore) Pause(jobID string, p ChangePause) error {
	if err := s.db.Model(&ChangeRecord{}).Where("job_id = ? AND state = ?", jobID, ChangeRunning).
		Updates(map[string]any{"state": ChangePaused, "was_paused": true, "finished_at": nil}).Error; err != nil {
		return err
	}
	if p.Request == "" {
		return nil
	}
	return s.db.Model(&ChangeRecord{}).Where("job_id = ? AND state = ? AND (request = '' OR request IS NULL)", jobID, ChangePaused).
		Updates(map[string]any{
			"request": p.Request, "progress": p.Progress, "current_bytes": p.CurrentBytes, "total_bytes": p.TotalBytes,
		}).Error
}

// Resume moves a paused install to running under a new job and returns it as
// it was, with its request. Only one of several callers gets it.
func (s *ChangeLogStore) Resume(jobID, newJobID string) (*ChangeRecord, error) {
	var rec ChangeRecord
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&rec, "job_id = ? AND state = ?", jobID, ChangePaused).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrChangeNotPaused
			}
			return err
		}
		if rec.Request == "" {
			return ErrChangeNotPaused
		}
		res := tx.Model(&ChangeRecord{}).Where("job_id = ? AND state = ?", jobID, ChangePaused).Updates(map[string]any{
			"state": ChangeRunning, "job_id": newJobID, "request": "", "beat_at": time.Now(),
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrChangeNotPaused
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// Drop ends a paused install as cancelled.
func (s *ChangeLogStore) Drop(jobID string) error {
	res := s.db.Model(&ChangeRecord{}).Where("job_id = ? AND state = ?", jobID, ChangePaused).
		Updates(map[string]any{"state": ChangeCancelled, "request": "", "finished_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrChangeNotPaused
	}
	return nil
}

// DropPausedOf ends the paused installs of that name, which is installed or
// removed again: what they waited for is asked for anew.
func (s *ChangeLogStore) DropPausedOf(kind, name string) error {
	return s.db.Model(&ChangeRecord{}).Where("kind = ? AND name = ? AND state = ?", kind, name, ChangePaused).
		Updates(map[string]any{"state": ChangeCancelled, "request": "", "finished_at": time.Now()}).Error
}

// Paused lists the paused installs, oldest first.
func (s *ChangeLogStore) Paused() ([]ChangeRecord, error) {
	var recs []ChangeRecord
	return recs, s.db.Where("state = ?", ChangePaused).Order("started_at").Order("id").Find(&recs).Error
}

// Finished lists the changes that are over, newest end first.
func (s *ChangeLogStore) Finished() ([]ChangeRecord, error) {
	var recs []ChangeRecord
	return recs, s.db.Omit("request").Where("state IN ?", finishedChangeStates).Order("finished_at DESC").Order("id").Find(&recs).Error
}

// Empty reports whether the log holds nothing.
func (s *ChangeLogStore) Empty() (bool, error) {
	var ids []string
	err := s.db.Model(&ChangeRecord{}).Limit(1).Pluck("id", &ids).Error
	return len(ids) == 0, err
}

// ClearFinished deletes the changes that are over.
func (s *ChangeLogStore) ClearFinished() error {
	return s.db.Where("state IN ?", finishedChangeStates).Delete(&ChangeRecord{}).Error
}

// Beat says that these jobs still run.
func (s *ChangeLogStore) Beat(jobIDs []string) error {
	if len(jobIDs) == 0 {
		return nil
	}
	return s.db.Model(&ChangeRecord{}).Where("job_id IN ? AND state = ?", jobIDs, ChangeRunning).Update("beat_at", time.Now()).Error
}

// Interrupt ends the running changes without a beat for longer than age: the
// frontend that ran them is gone. It ends all of them for an age of zero,
// which is right only at the start of a server that runs alone.
func (s *ChangeLogStore) Interrupt(age time.Duration) (int64, error) {
	now := time.Now()
	res := s.db.Model(&ChangeRecord{}).Where("state = ? AND beat_at <= ?", ChangeRunning, now.Add(-age)).Updates(map[string]any{
		"state": ChangeFailed, "error": changeInterruptedText, "error_key": ChangeKeyInterrupted, "finished_at": now,
	})
	return res.RowsAffected, res.Error
}

// Prune removes the changes that ended longer than maxAge ago and those
// beyond the newest keep. A maxAge of zero or less and a negative keep turn
// that limit off, as for the upgrade runs. The changes of upgrade runs count
// on their own, so one large run does not push out the single changes.
// Running and paused changes stay.
func (s *ChangeLogStore) Prune(maxAge time.Duration, keep int) (int64, error) {
	var total int64
	if maxAge > 0 {
		res := s.db.Where("state IN ? AND finished_at < ?", finishedChangeStates, time.Now().Add(-maxAge)).Delete(&ChangeRecord{})
		if res.Error != nil {
			return 0, res.Error
		}
		total = res.RowsAffected
	}
	if keep < 0 {
		return total, nil
	}
	for _, inRun := range []bool{false, true} {
		var ids []string
		if err := s.db.Model(&ChangeRecord{}).Where("state IN ? AND in_run = ?", finishedChangeStates, inRun).
			Order("finished_at DESC").Order("id").Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		for len(ids) > keep {
			batch := ids[max(keep, len(ids)-pruneBatch):]
			ids = ids[:len(ids)-len(batch)]
			res := s.db.Where("id IN ? AND state IN ?", batch, finishedChangeStates).Delete(&ChangeRecord{})
			if res.Error != nil {
				return total, res.Error
			}
			total += res.RowsAffected
		}
	}
	return total, nil
}
