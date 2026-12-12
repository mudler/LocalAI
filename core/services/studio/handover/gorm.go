package handover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// jobRow is a job as JSON in Data. The other columns are copies of its fields
// for the queries.
type jobRow struct {
	ID         string `gorm:"primaryKey;size:128"`
	Owner      string `gorm:"index:idx_studio_handovers_parent,priority:1;index:idx_studio_handovers_worker,priority:1;index:idx_studio_handovers_route,priority:1;index:idx_studio_handovers_code,priority:1;size:255;not null"`
	ParentChat string `gorm:"index:idx_studio_handovers_parent,priority:2;size:255"`
	WorkerChat string `gorm:"index:idx_studio_handovers_worker,priority:2;size:255"`
	Binding    string `gorm:"index:idx_studio_handovers_route,priority:2;size:255"`
	Chat       string `gorm:"index:idx_studio_handovers_route,priority:3;size:255"`
	Thread     string `gorm:"index:idx_studio_handovers_route,priority:4;size:255"`
	Code       string `gorm:"index:idx_studio_handovers_code,priority:2;size:64"`
	State      string `gorm:"index;size:32"`
	// Open is set while Working returns the job.
	Open    bool `gorm:"index"`
	Created time.Time
	Ended   time.Time
	Data    string `gorm:"type:text"`
	// Rev is bumped by Update; the bump takes the row lock, so a second
	// frontend's change waits for the first and then reads what it wrote.
	Rev int64
}

func (jobRow) TableName() string { return "studio_handovers" }

// ownerRow is the row that Add locks, so that two frontends check the owner's
// jobs one at a time.
type ownerRow struct {
	Owner string `gorm:"primaryKey;size:255"`
	Rev   int64
}

func (ownerRow) TableName() string { return "studio_handover_owners" }

type gormStore struct{ db *gorm.DB }

// NewGORM returns a Store on db (SQLite or PostgreSQL) and creates its tables.
func NewGORM(db *gorm.DB) (Store, error) {
	if db == nil {
		return nil, errors.New("handover: nil *gorm.DB")
	}
	if err := db.AutoMigrate(&jobRow{}, &ownerRow{}); err != nil {
		return nil, fmt.Errorf("handover: migrate: %w", err)
	}
	return &gormStore{db: db}, nil
}

func toRow(j Job) (jobRow, error) {
	raw, err := json.Marshal(j)
	if err != nil {
		return jobRow{}, err
	}
	return jobRow{ID: j.ID, Owner: j.Owner, ParentChat: j.ParentChat, WorkerChat: j.WorkerChat,
		Binding: j.Route.Binding, Chat: j.Route.Chat, Thread: j.Route.Thread, Code: j.Code,
		State: string(j.State), Open: j.working(), Created: j.Created.UTC(), Ended: j.Ended.UTC(), Data: string(raw)}, nil
}

func (r jobRow) job() (Job, error) { return decode([]byte(r.Data)) }

func ofRoute(q *gorm.DB, r Route) *gorm.DB {
	return q.Where("binding = ? AND chat = ? AND thread = ?", r.Binding, r.Chat, r.Thread)
}

func (s *gormStore) Add(ctx context.Context, j Job, limit int) error {
	row, err := toRow(j)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ownerRow{Owner: j.Owner}).Error; err != nil {
			return err
		}
		if err := tx.Model(&ownerRow{}).Where("owner = ?", j.Owner).UpdateColumn("rev", gorm.Expr("rev + 1")).Error; err != nil {
			return err
		}
		open := func() *gorm.DB {
			return tx.Model(&jobRow{}).Where("owner = ? AND state NOT IN ?", j.Owner, finalStates)
		}
		q := ofRoute(open(), j.Route)
		if j.Route == (Route{}) {
			q = q.Where("parent_chat = ?", j.ParentChat)
		}
		var n int64
		if err := q.Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(limit) {
			return ErrLimit
		}
		if j.Code != "" {
			if err := open().Where("code = ?", j.Code).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrCodeTaken
			}
		}
		// The primary key refuses an ID that exists.
		return tx.Create(&row).Error
	})
}

// take returns the one job of q, or ErrNotFound.
func take(q *gorm.DB) (jobRow, error) {
	var r jobRow
	err := q.Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return jobRow{}, ErrNotFound
	}
	return r, err
}

func (s *gormStore) Get(ctx context.Context, id string) (Job, error) {
	r, err := take(s.db.WithContext(ctx).Where("id = ?", id))
	if err != nil {
		return Job{}, err
	}
	return r.job()
}

func (s *gormStore) ByWorker(ctx context.Context, owner, workerChat string) (Job, error) {
	r, err := take(s.db.WithContext(ctx).Where("owner = ? AND worker_chat = ?", owner, workerChat).Order("created DESC, id DESC"))
	if err != nil {
		return Job{}, err
	}
	return r.job()
}

func (s *gormStore) Update(ctx context.Context, id string, change func(*Job) error) (Job, error) {
	var out Job
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&jobRow{}).Where("id = ?", id).UpdateColumn("rev", gorm.Expr("rev + 1"))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		r, err := take(tx.Where("id = ?", id))
		if err != nil {
			return err
		}
		cur, err := r.job()
		if err != nil {
			return err
		}
		// A second copy: change may write into the slices of the first.
		next, err := r.job()
		if err != nil {
			return err
		}
		if err := change(&next); err != nil {
			return err
		}
		keepIdentity(&next, cur)
		if err := checkRevive(cur, next); err != nil {
			return err
		}
		row, err := toRow(next)
		if err != nil {
			return err
		}
		row.Rev = r.Rev
		if err := tx.Select("*").Save(&row).Error; err != nil {
			return err
		}
		out, err = row.job()
		return err
	})
	if err != nil {
		return Job{}, err
	}
	return out, nil
}

func list(q *gorm.DB) ([]Job, error) {
	var rows []jobRow
	if err := q.Order("created, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(rows))
	for _, r := range rows {
		j, err := r.job()
		if err != nil {
			// One record that cannot be read must not stop the server from
			// running the others.
			xlog.Warn("handover: skipping a job that cannot be read", "id", r.ID)
			continue
		}
		out = append(out, j)
	}
	return out, nil
}

func (s *gormStore) ListRoute(ctx context.Context, owner string, r Route) ([]Job, error) {
	return list(ofRoute(s.db.WithContext(ctx).Where("owner = ?", owner), r))
}

func (s *gormStore) ListParent(ctx context.Context, owner, chatID string) ([]Job, error) {
	return list(s.db.WithContext(ctx).Where("owner = ? AND parent_chat = ?", owner, chatID))
}

func (s *gormStore) Working(ctx context.Context) ([]Job, error) {
	return list(s.db.WithContext(ctx).Where("open = ?", true))
}

func (s *gormStore) Prune(ctx context.Context, before time.Time) error {
	// A job with no end time is kept: nothing says how old it is.
	return s.db.WithContext(ctx).Where("open = ? AND ended > ? AND ended < ?", false, time.Unix(0, 0).UTC(), before.UTC()).
		Delete(&jobRow{}).Error
}

func (s *gormStore) Delete(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Where("id = ?", id).Delete(&jobRow{}).Error
}
