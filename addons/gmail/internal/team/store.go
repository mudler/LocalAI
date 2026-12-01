// SPDX-License-Identifier: MIT

// Package team stores the local roster and assignment metadata. Google remains
// the source of truth for event and task contents.
package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

var ErrUnknownMember = errors.New("unknown team member")
var ErrStaleAssignments = errors.New("assignments changed after the preview")

type Store struct{ db *sql.DB }

type Item struct {
	Kind string
	ID   string
}

// Open opens a database in the add-on's private data directory.
func Open(dir string) (*Store, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("team storage needs an absolute data directory")
	}
	path := filepath.Join(dir, "team.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	pragmas := url.Values{}
	pragmas.Add("_pragma", "foreign_keys=ON")
	pragmas.Add("_pragma", "busy_timeout=5000")
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: pragmas.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS members (
			team TEXT NOT NULL, principal TEXT NOT NULL,
			PRIMARY KEY (team, principal)
		)`,
		`CREATE TABLE IF NOT EXISTS assignments (
			team TEXT NOT NULL, kind TEXT NOT NULL, item TEXT NOT NULL, principal TEXT NOT NULL,
			PRIMARY KEY (team, kind, item, principal),
			FOREIGN KEY (team, principal) REFERENCES members(team, principal) ON DELETE RESTRICT
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("open team storage: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func valid(value string) bool {
	return value != "" && len(value) <= 256 && value == strings.TrimSpace(value) && !strings.ContainsAny(value, "\x00\r\n")
}

// AddMember registers a LocalAI user ID in the roster for one Google account.
func (s *Store) AddMember(ctx context.Context, team, principal string) error {
	if !valid(team) || !valid(principal) {
		return errors.New("invalid team or principal")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO members(team, principal) VALUES (?, ?)`, team, principal)
	return err
}

// RemoveMember refuses removal while the principal still has assignments.
func (s *Store) RemoveMember(ctx context.Context, team, principal string) error {
	if !valid(team) || !valid(principal) {
		return errors.New("invalid team or principal")
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM members WHERE team=? AND principal=?`, team, principal)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrUnknownMember
	}
	return nil
}

// Members returns the roster in a deterministic order.
func (s *Store) Members(ctx context.Context, team string) ([]string, error) {
	if !valid(team) {
		return nil, errors.New("invalid team")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT principal FROM members WHERE team = ? ORDER BY principal`, team)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var principal string
		if err := rows.Scan(&principal); err != nil {
			return nil, err
		}
		out = append(out, principal)
	}
	return out, rows.Err()
}

// MemberItems includes assignments to items that may no longer exist in Google.
func (s *Store) MemberItems(ctx context.Context, team, principal string) ([]Item, error) {
	if !valid(team) || !valid(principal) {
		return nil, errors.New("invalid team or principal")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT kind, item FROM assignments WHERE team=? AND principal=? ORDER BY kind, item`, team, principal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		var item Item
		if err := rows.Scan(&item.Kind, &item.ID); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// SetAssignments replaces an item's assignees atomically.
func (s *Store) SetAssignments(ctx context.Context, team, kind, item string, principals []string) error {
	return s.setAssignments(ctx, team, kind, item, principals, nil, false)
}

// SetAssignmentsIfCurrent prevents an approval from overwriting a concurrent change.
func (s *Store) SetAssignmentsIfCurrent(ctx context.Context, team, kind, item string, principals, expected []string) error {
	return s.setAssignments(ctx, team, kind, item, principals, expected, true)
}

func (s *Store) setAssignments(ctx context.Context, team, kind, item string, principals, expected []string, check bool) error {
	if !valid(team) || !valid(item) || (kind != "task" && kind != "event") || len(principals) > 50 {
		return errors.New("invalid assignment")
	}
	seen := make(map[string]bool, len(principals))
	for _, p := range principals {
		if !valid(p) || seen[p] {
			return errors.New("invalid or duplicate principal")
		}
		seen[p] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if check {
		rows, err := tx.QueryContext(ctx, `SELECT principal FROM assignments WHERE team=? AND kind=? AND item=? ORDER BY principal`, team, kind, item)
		if err != nil {
			return err
		}
		var current []string
		for rows.Next() {
			var principal string
			if err := rows.Scan(&principal); err != nil {
				_ = rows.Close()
				return err
			}
			current = append(current, principal)
		}
		err = rows.Err()
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if !slices.Equal(current, expected) {
			return ErrStaleAssignments
		}
	}
	for _, p := range principals {
		var found int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM members WHERE team=? AND principal=?`, team, p).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknownMember
		}
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM assignments WHERE team=? AND kind=? AND item=?`, team, kind, item); err != nil {
		return err
	}
	for _, p := range principals {
		if _, err := tx.ExecContext(ctx, `INSERT INTO assignments(team,kind,item,principal) VALUES(?,?,?,?)`, team, kind, item, p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Assignments(ctx context.Context, team, kind, item string) ([]string, error) {
	if !valid(team) || !valid(item) || (kind != "task" && kind != "event") {
		return nil, errors.New("invalid assignment")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT principal FROM assignments WHERE team=? AND kind=? AND item=? ORDER BY principal`, team, kind, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var principal string
		if err := rows.Scan(&principal); err != nil {
			return nil, err
		}
		out = append(out, principal)
	}
	return out, rows.Err()
}
