// SPDX-License-Identifier: MIT

// Package modelauth manages an administrator's upstream authorization for a
// cloud model. The configuration names a provider, never a bearer credential.
package modelauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/atomicfile"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type record struct {
	ID      string `gorm:"primaryKey;size:64"`
	Version int64
	Sealed  []byte
}

func (record) TableName() string { return "cloud_model_authorizations" }

// SQL is shared across frontends. Without an auth DB the data directory
// belongs to one LocalAI process, just like the personal MCP connector store.
type store struct {
	db  *gorm.DB
	dir string
	mu  sync.Mutex
	key func(context.Context) ([]byte, error)
}

func modelID(name string) string {
	sum := sha256.Sum256([]byte("cloud-proxy/openai/" + name))
	return hex.EncodeToString(sum[:])
}

func (s *store) sealer(ctx context.Context) (*connectors.Sealer, error) {
	k, err := s.key(ctx)
	if err != nil {
		return nil, err
	}
	return connectors.NewSealer(k)
}

func (s *store) read(ctx context.Context, name string, dst any) (int64, error) {
	id := modelID(name)
	var row record
	if s.db != nil {
		r := s.db.WithContext(ctx).Where("id = ?", id).Limit(1).Find(&row)
		if r.Error != nil || r.RowsAffected == 0 {
			return 0, r.Error
		}
	} else {
		var err error
		row, err = s.readFile(id)
		if err != nil || row.Version == 0 {
			return 0, err
		}
	}
	sealer, err := s.sealer(ctx)
	if err != nil {
		return 0, err
	}
	raw, err := sealer.Open("cloud-model|"+id, row.Sealed)
	if err != nil {
		return 0, err
	}
	return row.Version, json.Unmarshal(raw, dst)
}
func (s *store) readFile(id string) (record, error) {
	var row record
	raw, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
	if os.IsNotExist(err) {
		return row, nil
	}
	if err != nil {
		return row, err
	}
	err = json.Unmarshal(raw, &row)
	return row, err
}

var errConflict = errors.New("authorization changed, retry")

// Compare-and-swap consumes a login once and makes refresh leases effective
// even when requests reach different frontends.
func (s *store) write(ctx context.Context, name string, version int64, data any) error {
	sealer, err := s.sealer(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	id := modelID(name)
	sealed, err := sealer.Seal("cloud-model|"+id, raw)
	if err != nil {
		return err
	}
	next := record{ID: id, Version: version + 1, Sealed: sealed}
	if s.db != nil {
		q := s.db.WithContext(ctx)
		if version == 0 {
			q = q.Clauses(clause.OnConflict{DoNothing: true}).Create(&next)
		} else {
			q = q.Model(&record{}).Where("id = ? AND version = ?", id, version).Updates(map[string]any{"sealed": sealed, "version": next.Version})
		}
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return errConflict
		}
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	old, err := s.readFile(id)
	if err != nil {
		return err
	}
	if old.Version != version {
		return errConflict
	}
	return atomicfile.WriteJSON(filepath.Join(s.dir, id+".json"), next, 0600)
}
