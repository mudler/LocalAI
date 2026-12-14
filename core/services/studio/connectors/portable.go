// SPDX-License-Identifier: MIT
package connectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RestoredBinding keeps the polling cursor together with its sealed binding.
// Sender chat IDs and pending pairing codes belong only to the source.
type RestoredBinding struct {
	Binding Binding
	Offset  int64
}

// RestoreStore keeps a sealed batch outside the live binding list until handoff.
// A published batch leaves an empty receipt so retries cannot start another bot.
type RestoreStore interface {
	HoldBindingWrites(context.Context, []string) error
	ReleaseBindingWrites()
	SnapshotBindings(context.Context, []string) ([]RestoredBinding, error)
	StageRestore(context.Context, string, []RestoredBinding) error
	PendingRestore(context.Context, string) ([]RestoredBinding, bool, error)
	PublishRestore(context.Context, string) error
}

func (s *jsonStore) SnapshotBindings(_ context.Context, ids []string) ([]RestoredBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RestoredBinding
	for _, b := range s.d.Bindings {
		if slices.Contains(ids, b.AddonID) {
			out = append(out, RestoredBinding{b.clone(), s.d.Offsets[b.ID]})
		}
	}
	return out, nil
}

func (s *jsonStore) StageRestore(_ context.Context, id string, batch []RestoredBinding) error {
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.d.Restores == nil {
		s.d.Restores = make(map[string]json.RawMessage)
	}
	if _, ok := s.d.Restores[id]; ok {
		return nil
	}
	s.d.Restores[id] = raw
	if err := s.save(); err != nil {
		delete(s.d.Restores, id)
		return err
	}
	return nil
}

func (s *jsonStore) PendingRestore(_ context.Context, id string) ([]RestoredBinding, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.d.Restores[id]
	if !ok {
		return nil, false, nil
	}
	var batch []RestoredBinding
	err := json.Unmarshal(raw, &batch)
	return batch, true, err
}

func (s *jsonStore) PublishRestore(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.d.Restores[id]
	if !ok {
		return ErrNotFound
	}
	var batch []RestoredBinding
	if err := json.Unmarshal(raw, &batch); err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	before := s.d
	next := before
	next.Restores = maps.Clone(before.Restores)
	next.Bindings = maps.Clone(before.Bindings)
	next.Offsets = maps.Clone(before.Offsets)
	for _, r := range batch {
		b := r.Binding
		if _, exists := next.Bindings[b.ID]; exists {
			return ErrInvalid
		}
		next.Bindings[b.ID] = b
		next.Offsets[b.ID] = r.Offset
	}
	next.Restores[id] = json.RawMessage("[]")
	s.d = next
	if err := s.save(); err != nil {
		s.d = before
		return err
	}
	return nil
}

type restoreRow struct {
	ID    string `gorm:"primaryKey;size:128"`
	Batch []byte
}

func (restoreRow) TableName() string { return "studio_connector_restores" }

func (s *gormStore) SnapshotBindings(ctx context.Context, ids []string) ([]RestoredBinding, error) {
	var out []RestoredBinding
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		store := gormStore{db: tx}
		bindings, err := store.list(tx.Where("addon_id IN ?", ids))
		if err != nil {
			return err
		}
		for _, b := range bindings {
			off, _, err := store.Offset(ctx, b.ID)
			if err != nil {
				return err
			}
			out = append(out, RestoredBinding{b, off})
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, err
}

func (s *gormStore) StageRestore(ctx context.Context, id string, batch []RestoredBinding) error {
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&restoreRow{ID: id, Batch: raw}).Error
}

func (s *gormStore) PendingRestore(ctx context.Context, id string) ([]RestoredBinding, bool, error) {
	var row restoreRow
	err := s.db.WithContext(ctx).Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var batch []RestoredBinding
	err = json.Unmarshal(row.Batch, &batch)
	return batch, true, err
}

func (s *gormStore) PublishRestore(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row restoreRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		var batch []RestoredBinding
		if err := json.Unmarshal(row.Batch, &batch); err != nil {
			return err
		}
		for _, r := range batch {
			if err := tx.Create(rowOf(r.Binding)).Error; err != nil {
				return err
			}
			if err := tx.Create(&stateRow{Binding: r.Binding.ID, Offset: r.Offset}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&row).Update("batch", []byte("[]")).Error
	})
}
