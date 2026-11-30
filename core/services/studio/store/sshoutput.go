package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/atomicfile"
	"gorm.io/gorm"
)

// A command output is private chat data, not a versioned workspace blob.
// Keep the verified bytes and their identity in a single atomic object: a
// database row, or a generated private file in the single-owner JSON store.
var outputKey = regexp.MustCompile(`^[a-f0-9]{32}-(stdout|stderr)\.txt$`)
var errOutputLimit = errors.New("chat output limit reached")

type commandOutput struct {
	ChatID string `gorm:"primaryKey;size:128"`
	Key    string `gorm:"primaryKey;size:64"`
	Bytes  []byte
	Size   int64
}

func (commandOutput) TableName() string { return "studio_command_outputs" }
func (s *gormStore) PutOutput(ctx context.Context, user, id, key string, data []byte, quota int64) error {
	if !outputKey.MatchString(key) {
		return session.ErrInvalid
	}
	return outputTransaction(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		// A no-op UPDATE locks the live chat row on both SQLite and Postgres.
		// DeleteChat takes the same lock before removing the child rows.
		q := tx.Model(&chatRow{}).Where("id = ? AND principal = ?", id, user).UpdateColumn("next_entry", gorm.Expr("next_entry"))
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return session.ErrNotFound
		}
		var usage struct{ Count, Total int64 }
		if err := tx.Model(&commandOutput{}).Where("chat_id = ?", id).Select("count(*) as count, coalesce(sum(size),0) as total").Scan(&usage).Error; err != nil {
			return err
		}
		if usage.Count >= 128 || int64(len(data)) > quota-usage.Total {
			return errOutputLimit
		}
		return tx.Create(&commandOutput{ChatID: id, Key: key, Bytes: data, Size: int64(len(data))}).Error
	})
}

// SQLite can reject COMMIT while leaving the transaction active (e.g. a
// deferred constraint). database/sql marks its Tx done at that point. Keep
// the connection pinned so rollback actually runs before returning it to the pool.
func outputTransaction(db *gorm.DB, write func(*gorm.DB) error) error {
	if db.Dialector.Name() != "sqlite" {
		return db.Transaction(write)
	}
	return db.Connection(func(conn *gorm.DB) error {
		tx := conn.Session(&gorm.Session{SkipDefaultTransaction: true})
		if err := tx.Exec("BEGIN IMMEDIATE").Error; err != nil {
			return err
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.WithContext(context.Background()).Exec("ROLLBACK").Error
			}
		}()
		if err := write(tx); err != nil {
			return err
		}
		if err := tx.Exec("COMMIT").Error; err != nil {
			return err
		}
		committed = true
		return nil
	})
}
func (s *gormStore) ReadOutput(ctx context.Context, user, id, key string) ([]byte, error) {
	var r commandOutput
	db := s.db.WithContext(ctx)
	q := db.Where("chat_id IN (?) AND key = ?", db.Model(&chatRow{}).Select("id").Where("id = ? AND principal = ?", id, user), key).Limit(1).Find(&r)
	if q.Error != nil {
		return nil, q.Error
	}
	if q.RowsAffected != 1 {
		return nil, session.ErrNotFound
	}
	return r.Bytes, nil
}
func (s *jsonStore) PutOutput(ctx context.Context, user, id, key string, data []byte, quota int64) error {
	if !outputKey.MatchString(key) {
		return session.ErrInvalid
	}
	c, unlock, err := s.get(user, id)
	if err != nil {
		return err
	}
	defer unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	used := int64(0)
	count := 0
	if s.dir == "" {
		for k, b := range c.outputs {
			if k == key {
				return session.ErrExists
			}
			count++
			used += int64(len(b))
		}
	} else {
		dir := s.file(id, ".outputs")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		items, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, it := range items {
			if !outputKey.MatchString(it.Name()) {
				continue
			}
			if it.Name() == key {
				return session.ErrExists
			}
			st, err := it.Info()
			if err != nil {
				return err
			}
			used += st.Size()
			count++
		}
	}
	if count >= 128 || int64(len(data)) > quota-used {
		return errOutputLimit
	}
	if s.dir != "" {
		path := filepath.Join(s.file(id, ".outputs"), key)
		renamed, err := atomicfile.WriteWith(path, data, 0600, atomicfile.Options{})
		if renamed && err != nil {
			return errors.Join(err, os.Remove(path))
		}
		return err
	}
	if c.outputs == nil {
		c.outputs = map[string][]byte{}
	}
	c.outputs[key] = append([]byte(nil), data...)
	return nil
}
func (s *jsonStore) ReadOutput(_ context.Context, user, id, key string) ([]byte, error) {
	if !outputKey.MatchString(key) {
		return nil, session.ErrNotFound
	}
	c, unlock, err := s.get(user, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if s.dir != "" {
		b, err := os.ReadFile(filepath.Join(s.file(id, ".outputs"), key))
		if errors.Is(err, fs.ErrNotExist) {
			err = session.ErrNotFound
		}
		return b, err
	}
	b, ok := c.outputs[key]
	if !ok {
		return nil, session.ErrNotFound
	}
	return append([]byte(nil), b...), nil
}
func (s *Incognito) PutOutput(ctx context.Context, user, id, key string, data []byte, quota int64) error {
	return s.pick(id).PutOutput(ctx, user, id, key, data, quota)
}
func (s *Incognito) ReadOutput(ctx context.Context, user, id, key string) ([]byte, error) {
	return s.pick(id).ReadOutput(ctx, user, id, key)
}
