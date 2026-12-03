// SPDX-License-Identifier: MIT
package triggers

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// EventCursor is the state of one polled source of a watched event: an
// owner's (add-on, type, connection, setup). It holds no content of the
// source: the cursor is the add-on's own place in it.
type EventCursor struct {
	Key   string
	Owner string
	Addon string
	Type  string
	// Cursor is opaque; empty before the first poll.
	Cursor string
	// Polled is the last poll that worked, Next when the next one is due.
	Polled time.Time
	Next   time.Time
	// Failures counts the polls in a row that failed, since FailingSince.
	Failures     int
	FailingSince time.Time
}

type eventCursorRow struct {
	Key          string `gorm:"primaryKey;size:64"`
	Owner        string `gorm:"size:255"`
	Addon        string `gorm:"size:64"`
	Type         string `gorm:"size:128"`
	Cursor       string // at most contract.MaxEventCursor bytes
	Polled       time.Time
	Next         time.Time
	Failures     int
	FailingSince time.Time
}

func (eventCursorRow) TableName() string { return "studio_event_cursors" }

func (s *gormStore) EventCursors(ctx context.Context) ([]EventCursor, error) {
	var rows []eventCursorRow
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EventCursor, len(rows))
	for i, r := range rows {
		out[i] = EventCursor(r)
		out[i].Polled, out[i].Next, out[i].FailingSince = utc(r.Polled), utc(r.Next), utc(r.FailingSince)
	}
	sortCursors(out)
	return out, nil
}

func (s *gormStore) PutEventCursor(ctx context.Context, c EventCursor) error {
	row := eventCursorRow(c)
	row.Polled, row.Next, row.FailingSince = utc(c.Polled), utc(c.Next), utc(c.FailingSince)
	return s.db.WithContext(ctx).Save(&row).Error
}

func (s *gormStore) DeleteEventCursor(ctx context.Context, key string) error {
	return s.db.WithContext(ctx).Where(&eventCursorRow{Key: key}).Delete(&eventCursorRow{}).Error
}

func sortCursors(cs []EventCursor) {
	slices.SortFunc(cs, func(a, b EventCursor) int { return cmp.Compare(a.Key, b.Key) })
}
