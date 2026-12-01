// SPDX-License-Identifier: MIT
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure Go, so the add-on needs no C toolchain
)

// Store is the history file. Every call names the owner; one owner never
// reaches the history of another.
type Store struct {
	db  *sql.DB
	Now func() time.Time
}

// A row with deleted above zero is a tombstone: its record is emptied and the
// row stays only so that no later write brings the entry back.
const schema = `
CREATE TABLE IF NOT EXISTS entries (
  owner TEXT NOT NULL,
  id TEXT NOT NULL,
  type TEXT NOT NULL,
  entry TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL,
  created INTEGER NOT NULL,
  updated INTEGER NOT NULL,
  deleted INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (owner, id)
);
CREATE INDEX IF NOT EXISTS entries_by_type ON entries(owner, type, deleted, created);
PRAGMA user_version = 1;
`

// Open opens the history file in dir, and makes it when it is missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "history.sqlite")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	// One connection serializes the writes, so a save and a delete of the
	// same entry never interleave.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, Now: time.Now}, nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) millis() int64 { return s.Now().UnixMilli() }

// List returns the newest live entries of one workspace, at most limit of
// them, and the tombstones of that workspace, newest deletion first.
func (s *Store) List(ctx context.Context, owner, typ string, limit int) ([]Entry, []Tombstone, error) {
	if err := checkType(typ); err != nil {
		return nil, nil, err
	}
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, type, entry, created, updated, version FROM entries
		WHERE owner = ? AND type = ? AND deleted = 0 ORDER BY created DESC, id DESC LIMIT ?`, owner, typ, limit)
	if err != nil {
		return nil, nil, err
	}
	entries := []Entry{}
	for rows.Next() {
		var e Entry
		var raw string
		if err := rows.Scan(&e.ID, &e.Type, &raw, &e.CreatedAt, &e.UpdatedAt, &e.Version); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		e.Entry = json.RawMessage(raw)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	_ = rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT id, type, version, deleted FROM entries
		WHERE owner = ? AND type = ? AND deleted > 0 ORDER BY deleted DESC, id DESC`, owner, typ)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	dead := []Tombstone{}
	for rows.Next() {
		var t Tombstone
		if err := rows.Scan(&t.ID, &t.Type, &t.Version, &t.DeletedAt); err != nil {
			return nil, nil, err
		}
		dead = append(dead, t)
	}
	return entries, dead, rows.Err()
}

type row struct {
	typ     string
	created int64
	version int64
	deleted int64
}

func lookup(ctx context.Context, tx *sql.Tx, owner, id string) (*row, error) {
	var r row
	err := tx.QueryRowContext(ctx, `SELECT type, created, version, deleted FROM entries WHERE owner = ? AND id = ?`, owner, id).
		Scan(&r.typ, &r.created, &r.version, &r.deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Put saves a new or changed entry and returns it with its version. An entry
// the owner deleted is never written again (ErrDeleted), and an entry keeps
// the workspace of its first save. A save beyond MaxPerType turns the oldest
// entries of the workspace into tombstones.
func (s *Store) Put(ctx context.Context, owner string, e Entry) (Entry, error) {
	if err := normalize(&e); err != nil {
		return e, err
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := lookup(ctx, tx, owner, e.ID)
		if err != nil {
			return err
		}
		now := s.millis()
		if e.UpdatedAt == 0 {
			e.UpdatedAt = now
		}
		switch {
		case old == nil:
			if e.CreatedAt == 0 {
				e.CreatedAt = now
			}
			e.Version = 1
			_, err = tx.ExecContext(ctx, `INSERT INTO entries(owner, id, type, entry, version, created, updated) VALUES(?,?,?,?,?,?,?)`,
				owner, e.ID, e.Type, string(e.Entry), e.Version, e.CreatedAt, e.UpdatedAt)
		case old.deleted > 0:
			return ErrDeleted
		case old.typ != e.Type:
			return invalid("an entry stays in the workspace of its first save")
		default:
			if e.CreatedAt == 0 {
				e.CreatedAt = old.created
			}
			e.Version = old.version + 1
			_, err = tx.ExecContext(ctx, `UPDATE entries SET entry = ?, version = ?, created = ?, updated = ? WHERE owner = ? AND id = ?`,
				string(e.Entry), e.Version, e.CreatedAt, e.UpdatedAt, owner, e.ID)
		}
		if err != nil {
			return err
		}
		return s.trim(ctx, tx, owner, e.Type, now)
	})
	return e, err
}

// trim turns the live entries of a workspace beyond MaxPerType into
// tombstones, oldest first, and forgets the tombstones beyond MaxTombstones,
// oldest deletion first.
func (s *Store) trim(ctx context.Context, tx *sql.Tx, owner, typ string, now int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE entries SET entry = '', version = version + 1, deleted = ?
		WHERE owner = ? AND id IN (SELECT id FROM entries WHERE owner = ? AND type = ? AND deleted = 0
		ORDER BY created DESC, id DESC LIMIT -1 OFFSET ?)`, now, owner, owner, typ, MaxPerType); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM entries
		WHERE owner = ? AND id IN (SELECT id FROM entries WHERE owner = ? AND type = ? AND deleted > 0
		ORDER BY deleted DESC, id DESC LIMIT -1 OFFSET ?)`, owner, owner, typ, MaxTombstones)
	return err
}

// Delete turns an entry into a tombstone. Deleting twice is not an error, and
// deleting an id the store has not seen yet records a tombstone too: the
// Studio deletes at once while the first save of the same entry may still be
// on its way, and that save must not win.
func (s *Store) Delete(ctx context.Context, owner, typ, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := checkType(typ); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := lookup(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		now := s.millis()
		switch {
		case old == nil:
			_, err = tx.ExecContext(ctx, `INSERT INTO entries(owner, id, type, version, created, updated, deleted) VALUES(?,?,?,?,?,?,?)`,
				owner, id, typ, 1, now, now, now)
		case old.deleted > 0:
			return nil
		default:
			typ = old.typ
			_, err = tx.ExecContext(ctx, `UPDATE entries SET entry = '', version = version + 1, deleted = ? WHERE owner = ? AND id = ?`, now, owner, id)
		}
		if err != nil {
			return err
		}
		return s.trim(ctx, tx, owner, typ, now)
	})
}

// Clear deletes every live entry of one workspace, or of all of them when typ
// is empty, and returns how many it deleted. A before above zero (Unix
// milliseconds) limits it to the entries made up to that time: a Clear the
// Studio queued while it could not reach the add-on must not delete what was
// made after it, on another device.
func (s *Store) Clear(ctx context.Context, owner, typ string, before int64) (int, error) {
	types := Types
	if typ != "" {
		if err := checkType(typ); err != nil {
			return 0, err
		}
		types = []string{typ}
	}
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.millis()
		for _, t := range types {
			q := `UPDATE entries SET entry = '', version = version + 1, deleted = ? WHERE owner = ? AND type = ? AND deleted = 0`
			params := []any{now, owner, t}
			if before > 0 {
				q += ` AND created <= ?`
				params = append(params, before)
			}
			res, err := tx.ExecContext(ctx, q, params...)
			if err != nil {
				return err
			}
			k, _ := res.RowsAffected()
			n += int(k)
			if err := s.trim(ctx, tx, owner, t, now); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}
