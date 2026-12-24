package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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

// droppedTraces is the trace floor of a chat that keeps no trace any more.
const droppedTraces = math.MaxInt32

func (s *gormStore) PutTrace(ctx context.Context, principal, id string, t session.TurnTrace) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("studio store: encode trace: %w", err)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The lock of the chat row, so a delete or a truncate cannot run
		// between the checks and the write and leave a record behind.
		q := tx.Model(&chatRow{}).Where("id = ? AND principal = ?", id, principal).UpdateColumn("next_entry", gorm.Expr("next_entry"))
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return session.ErrNotFound
		}
		var floor int
		if err := tx.Model(&chatRow{}).Where("id = ?", id).Select("trace_floor").Row().Scan(&floor); err != nil {
			return err
		}
		if t.Turn <= floor {
			return nil
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&traceRow{ChatID: id, Turn: t.Turn, Body: string(raw)}).Error
	})
}

// ownsTraces is ErrNotFound unless the chat is one of principal.
func (s *gormStore) ownsTraces(ctx context.Context, principal, id string) error {
	var ids []string
	if err := s.db.WithContext(ctx).Model(&chatRow{}).Where("id = ? AND principal = ?", id, principal).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return session.ErrNotFound
	}
	return nil
}

// decodeTrace reads one stored record. One that cannot be read is left out,
// so that it does not stop the other turns.
func decodeTrace(id string, turn int, raw []byte) (session.TurnTrace, bool) {
	var t session.TurnTrace
	if err := json.Unmarshal(raw, &t); err != nil {
		xlog.Warn("studio store: leaving out a damaged trace record", "chat", id, "turn", turn, "error", err)
		return session.TurnTrace{}, false
	}
	return t, true
}

func (s *gormStore) TurnTrace(ctx context.Context, principal, id string, turn int) (session.TurnTrace, bool, error) {
	if err := s.ownsTraces(ctx, principal, id); err != nil {
		return session.TurnTrace{}, false, err
	}
	var rows []traceRow
	if err := s.db.WithContext(ctx).Where("chat_id = ? AND turn = ?", id, turn).Find(&rows).Error; err != nil {
		return session.TurnTrace{}, false, err
	}
	if len(rows) == 0 {
		return session.TurnTrace{}, false, nil
	}
	t, ok := decodeTrace(id, turn, []byte(rows[0].Body))
	return t, ok, nil
}

func (s *gormStore) DropTraces(ctx context.Context, principal, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The update takes the lock of the chat row, as in PutTrace.
		q := tx.Model(&chatRow{}).Where("id = ? AND principal = ?", id, principal).UpdateColumn("trace_floor", droppedTraces)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return session.ErrNotFound
		}
		return tx.Where("chat_id = ?", id).Delete(&traceRow{}).Error
	})
}

func (s *gormStore) TraceTurns(ctx context.Context, principal, id string) ([]int, error) {
	if err := s.ownsTraces(ctx, principal, id); err != nil {
		return nil, err
	}
	var turns []int
	if err := s.db.WithContext(ctx).Model(&traceRow{}).Where("chat_id = ?", id).Order("turn").Pluck("turn", &turns).Error; err != nil {
		return nil, err
	}
	return turns, nil
}

// raiseTraceFloor records the highest turn among the entries that a truncate
// after seq keep removes. The turn count is raised with it: a turn that did
// not end is not counted yet, and the next one must not take its number.
func raiseTraceFloor(tx *gorm.DB, id string, keep int64) error {
	var last int
	if err := tx.Model(&entryRow{}).Where("chat_id = ? AND seq > ?", id, keep).Select("COALESCE(MAX(turn), 0)").Row().Scan(&last); err != nil {
		return err
	}
	if err := tx.Model(&chatRow{}).Where("id = ? AND trace_floor < ?", id, last).UpdateColumn("trace_floor", last).Error; err != nil {
		return err
	}
	return tx.Model(&chatRow{}).Where("id = ? AND turns < ?", id, last).UpdateColumn("turns", last).Error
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

// The JSON store keeps the trace of each turn in a file of its own, in a
// folder next to the transcript, or, with no directory, in the slot of the
// chat. A trace can be large, so a write touches one turn and a store with a
// directory does not hold it in memory.

func (s *jsonStore) traceFile(id string, turn int) string {
	return filepath.Join(s.file(id, ".trace"), strconv.Itoa(turn)+".json")
}

// traceTurns lists the turns with a record, in order. The caller holds the
// lock of the chat.
func (s *jsonStore) traceTurns(id string, c *chatSlot) ([]int, error) {
	var turns []int
	if s.dir == "" {
		for turn := range c.traces {
			turns = append(turns, turn)
		}
	} else {
		files, err := os.ReadDir(s.file(id, ".trace"))
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			// A temporary file of a write that did not end has another name.
			name, ok := strings.CutSuffix(f.Name(), ".json")
			if turn, err := strconv.Atoi(name); ok && err == nil {
				turns = append(turns, turn)
			}
		}
	}
	slices.Sort(turns)
	return turns, nil
}

// readTrace returns the record of one turn. The caller holds the lock of the
// chat.
func (s *jsonStore) readTrace(id string, c *chatSlot, turn int) (session.TurnTrace, bool, error) {
	raw, ok := c.traces[turn]
	if s.dir != "" {
		var err error
		raw, err = os.ReadFile(s.traceFile(id, turn)) // #nosec G304 -- the path is a file of the store directory
		if errors.Is(err, os.ErrNotExist) {
			return session.TurnTrace{}, false, nil
		}
		if err != nil {
			return session.TurnTrace{}, false, err
		}
		ok = true
	}
	if !ok {
		return session.TurnTrace{}, false, nil
	}
	t, ok := decodeTrace(id, turn, raw)
	return t, ok, nil
}

func (s *jsonStore) PutTrace(_ context.Context, principal, id string, t session.TurnTrace) error {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return err
	}
	defer unlock()
	if t.Turn <= c.TraceFloor {
		return nil
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("studio store: encode trace: %w", err)
	}
	if s.dir == "" {
		if c.traces == nil {
			c.traces = map[int][]byte{}
		}
		c.traces[t.Turn] = raw
		return nil
	}
	if err := os.MkdirAll(s.file(id, ".trace"), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(s.traceFile(id, t.Turn), raw, 0o600)
}

func (s *jsonStore) TurnTrace(_ context.Context, principal, id string, turn int) (session.TurnTrace, bool, error) {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return session.TurnTrace{}, false, err
	}
	defer unlock()
	return s.readTrace(id, c, turn)
}

func (s *jsonStore) DropTraces(_ context.Context, principal, id string) error {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return err
	}
	defer unlock()
	next := c.chatState
	next.TraceFloor = droppedTraces
	if err := s.save(&next); err != nil {
		return err
	}
	c.chatState = next
	c.traces = nil
	if s.dir == "" {
		return nil
	}
	return os.RemoveAll(s.file(id, ".trace"))
}

func (s *jsonStore) TraceTurns(_ context.Context, principal, id string) ([]int, error) {
	c, unlock, err := s.get(principal, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.traceTurns(id, c)
}

// raiseTraceFloor is the gormStore one for the JSON store: entries is the
// transcript before the cut. The caller holds the lock of the chat.
func (s *jsonStore) raiseTraceFloor(c *chatSlot, entries []session.Entry, keep int64) error {
	last := 0
	for _, e := range entries {
		if e.Seq > keep {
			last = max(last, e.Turn)
		}
	}
	if last <= c.TraceFloor && last <= c.Rec.Turns {
		return nil
	}
	next := c.chatState
	next.TraceFloor = max(next.TraceFloor, last)
	next.Rec.Turns = max(next.Rec.Turns, last)
	if err := s.save(&next); err != nil {
		return err
	}
	c.chatState = next
	return nil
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
	turns, err := s.traceTurns(id, c)
	if err != nil {
		return err
	}
	for _, turn := range turns {
		// With no entry left, first does not matter: every trace goes.
		if left && turn < first {
			continue
		}
		if s.dir == "" {
			delete(c.traces, turn)
		} else if err := os.Remove(s.traceFile(id, turn)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
