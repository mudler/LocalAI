// Package hosthistory keeps the history of the telemetry of hosttelemetry in
// the database: a row for each machine and 5 minutes, and a row for each
// machine and UTC day. A row holds counters and machine readings only, never a
// model name or request content.
//
// The rows are written from the in-memory history of the Hub by a Recorder, on
// its own goroutine: a database that is slow or broken costs history, never a
// request. A write replaces the row of its machine and time, and only when it
// knows more (hosttelemetry.Stats.Weight), so writing twice, or from a second
// frontend, never counts anything twice.
package hosthistory

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

const (
	// Width is the time that one interval row covers.
	Width = 5 * time.Minute
	day   = 24 * time.Hour

	intervalTable = "worker_history_intervals"
	dayTable      = "worker_history_days"
	// writeBatch bounds the rows of one INSERT, within the parameter limit of
	// either database.
	writeBatch = 100
)

// Row is the Stats of one machine from Start, a Unix time in seconds, for Width
// or for one UTC day.
type Row struct {
	NodeID string              `gorm:"primaryKey;size:64"`
	Start  int64               `gorm:"primaryKey;autoIncrement:false;index"`
	Stats  hosttelemetry.Stats `gorm:"embedded"`
}

type intervalRow struct {
	Row `gorm:"embedded"`
}

func (intervalRow) TableName() string { return intervalTable }

type dayRow struct {
	Row `gorm:"embedded"`
}

func (dayRow) TableName() string { return dayTable }

// Store reads and writes the history tables.
type Store struct{ db *gorm.DB }

// NewStore creates the tables when they are missing.
func NewStore(ctx context.Context, db *gorm.DB) (*Store, error) {
	// Frontends of a cluster start together on one database.
	if err := advisorylock.WithLockCtx(ctx, db, advisorylock.KeySchemaMigrate, func() error {
		return db.WithContext(ctx).AutoMigrate(&intervalRow{}, &dayRow{})
	}); err != nil {
		return nil, fmt.Errorf("migrating the history tables: %w", err)
	}
	return &Store{db: db}, nil
}

// upsert writes rows into table. A row that is there is replaced only by one
// with a greater weight.
func (s *Store) upsert(ctx context.Context, table string, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Table(table).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}, {Name: "start"}},
		UpdateAll: true,
		Where:     clause.Where{Exprs: []clause.Expression{gorm.Expr("excluded.weight > " + table + ".weight")}},
	}).CreateInBatches(&rows, writeBatch).Error
}

// rows returns the rows of table that start in [from, to), of one machine, or
// of every machine when id is empty.
func (s *Store) rows(ctx context.Context, table, id string, from, to time.Time) ([]Row, error) {
	q := s.db.WithContext(ctx).Table(table).Where("start >= ? AND start < ?", from.Unix(), to.Unix())
	if id != "" {
		q = q.Where("node_id = ?", id)
	}
	var out []Row
	if err := q.Order("start, node_id").Find(&out).Error; err != nil {
		return nil, fmt.Errorf("reading %s: %w", table, err)
	}
	return out, nil
}

// IntervalRows returns the interval rows that start in [from, to).
func (s *Store) IntervalRows(ctx context.Context, id string, from, to time.Time) ([]Row, error) {
	return s.rows(ctx, intervalTable, id, from, to)
}

// DayRows returns the day rows that start in [from, to).
func (s *Store) DayRows(ctx context.Context, id string, from, to time.Time) ([]Row, error) {
	return s.rows(ctx, dayTable, id, from, to)
}

func (s *Store) prune(ctx context.Context, table string, before time.Time) error {
	if err := s.db.WithContext(ctx).Table(table).Where("start < ?", before.Unix()).Delete(&Row{}).Error; err != nil {
		return fmt.Errorf("removing old rows of %s: %w", table, err)
	}
	return nil
}
