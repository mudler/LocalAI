package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The trace of a turn is what it sent to the model. It is private chat data:
// it goes with its chat and with the turns that a truncate removes.

type traceRow struct {
	ChatID string `gorm:"primaryKey;size:128"`
	Turn   int    `gorm:"primaryKey;autoIncrement:false"`
	Body   string `gorm:"type:text"`
}

func (traceRow) TableName() string { return "studio_traces" }

func (s *gormStore) PutTrace(ctx context.Context, principal, id string, t session.TurnTrace) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("studio store: encode trace: %w", err)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A no-op UPDATE locks the chat row, so a delete or a truncate cannot
		// run between the check and the write and leave a record behind.
		q := tx.Model(&chatRow{}).Where("id = ? AND principal = ?", id, principal).UpdateColumn("next_entry", gorm.Expr("next_entry"))
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return session.ErrNotFound
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&traceRow{ChatID: id, Turn: t.Turn, Body: string(raw)}).Error
	})
}

func (s *gormStore) Traces(ctx context.Context, principal, id string) ([]session.TurnTrace, error) {
	if _, err := s.GetChat(ctx, principal, id); err != nil {
		return nil, err
	}
	var rows []traceRow
	if err := s.db.WithContext(ctx).Where("chat_id = ?", id).Order("turn").Find(&rows).Error; err != nil {
		return nil, err
	}
	var out []session.TurnTrace
	for _, r := range rows {
		var t session.TurnTrace
		if err := json.Unmarshal([]byte(r.Body), &t); err != nil {
			return nil, fmt.Errorf("studio store: decode trace of turn %d: %w", r.Turn, err)
		}
		out = append(out, t)
	}
	return out, nil
}

// cutTraceRows deletes the traces that a truncate after seq keep makes wrong:
// those from the first turn that loses an entry (turn 0 is no turn), or all of
// them when no entry is left.
func cutTraceRows(tx *gorm.DB, id string, keep int64) error {
	var left int64
	if err := tx.Model(&entryRow{}).Where("chat_id = ? AND seq <= ?", id, keep).Count(&left).Error; err != nil {
		return err
	}
	q := tx.Where("chat_id = ?", id)
	if left > 0 {
		var first int
		if err := tx.Model(&entryRow{}).Where("chat_id = ? AND seq > ? AND turn > 0", id, keep).Select("COALESCE(MIN(turn), 0)").Row().Scan(&first); err != nil {
			return err
		}
		if first == 0 {
			return nil
		}
		q = q.Where("turn >= ?", first)
	}
	return q.Delete(&traceRow{}).Error
}

// The JSON store keeps the traces of a chat ordered by turn, in one file next
// to the transcript or, with no directory, in the slot of the chat. A trace
// can be large, so a store with a directory does not hold it in memory.

// readTraces returns the traces of c. The caller holds the lock of the chat.
func (s *jsonStore) readTraces(id string, c *chatSlot) ([]session.TurnTrace, error) {
	raw := c.traces
	if s.dir != "" {
		var err error
		raw, err = os.ReadFile(s.file(id, ".trace")) // #nosec G304 -- the path is a file of the store directory
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var out []session.TurnTrace
	if err := json.Unmarshal(raw, &out); err != nil {
		// A damaged record must not stop an edit of the chat, which rewrites it.
		xlog.Warn("studio store: dropping a damaged trace file", "chat", id, "error", err)
		return nil, nil
	}
	return out, nil
}

// writeTraces replaces the traces of c. The caller holds the lock of the chat.
func (s *jsonStore) writeTraces(id string, c *chatSlot, traces []session.TurnTrace) error {
	raw, err := json.Marshal(traces)
	if err != nil {
		return fmt.Errorf("studio store: encode trace: %w", err)
	}
	if s.dir == "" {
		c.traces = raw
		return nil
	}
	return atomicfile.Write(s.file(id, ".trace"), raw, 0o600)
}

func (s *jsonStore) PutTrace(_ context.Context, principal, id string, t session.TurnTrace) error {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return err
	}
	defer unlock()
	traces, err := s.readTraces(id, c)
	if err != nil {
		return err
	}
	i, found := slices.BinarySearchFunc(traces, t.Turn, func(have session.TurnTrace, turn int) int { return have.Turn - turn })
	if found {
		traces[i] = t
	} else {
		traces = slices.Insert(traces, i, t)
	}
	return s.writeTraces(id, c, traces)
}

func (s *jsonStore) Traces(_ context.Context, principal, id string) ([]session.TurnTrace, error) {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.readTraces(id, c)
}

// cutTraces is cutTraceRows for the JSON store: entries is the transcript
// before the cut. The caller holds the lock of the chat.
func (s *jsonStore) cutTraces(id string, c *chatSlot, entries []session.Entry, keep int64) error {
	left, first := false, 0
	for _, e := range entries {
		switch {
		case e.Seq <= keep:
			left = true
		case e.Turn > 0 && (first == 0 || e.Turn < first):
			first = e.Turn
		}
	}
	if left && first == 0 {
		return nil
	}
	traces, err := s.readTraces(id, c)
	if err != nil {
		return err
	}
	// With no entry left, first does not matter: every trace goes.
	kept := slices.DeleteFunc(slices.Clone(traces), func(t session.TurnTrace) bool { return !left || t.Turn >= first })
	if len(kept) == len(traces) {
		return nil
	}
	return s.writeTraces(id, c, kept)
}
