// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	_ "modernc.org/sqlite" // the same SQLite engine as in-process LocalAI writers
)

// LocalAI's main databases use the pure Go engine even in cgo builds. A
// second SQLite library in the same process would not share lock bookkeeping.
// Never open the live file with os.Open just to probe its header either.
func snapshotCore(ctx context.Context, name, dst string) error {
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(name))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", dst)
	return err
}

func sqliteReadOnlyURI(name string) string {
	// Keep drive letters in the path instead of a URL authority on
	// Windows. SQLite accepts slashes on all supported platforms.
	escaped := strings.ReplaceAll(url.PathEscape(filepath.ToSlash(name)), "%2F", "/")
	return "file:" + escaped + "?mode=ro&_pragma=busy_timeout(5000)"
}

func sqlitePath(dsn string) (string, error) {
	name, _, _ := strings.Cut(dsn, "?")
	if strings.HasPrefix(name, "file:") {
		u, err := url.Parse(name)
		if err != nil || u.Host != "" {
			return "", errors.New("invalid SQLite file URL")
		}
		name = u.Path
		if name == "" {
			name, err = url.PathUnescape(u.Opaque)
			if err != nil {
				return "", errors.New("invalid SQLite file URL")
			}
		}
	}
	if name == "" || name == ":memory:" || strings.Contains(dsn, "mode=memory") {
		return "", errors.New("replication needs a persistent database")
	}
	return filepath.Abs(filepath.FromSlash(name))
}

func readBolt(file string, use func(*bolt.Tx) error) error {
	db, err := bolt.Open(file, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.View(use)
}

func checkBolt(file string) error {
	return readBolt(file, func(tx *bolt.Tx) error {
		var err error
		// Drain the checker before closing the read transaction.
		for range tx.Check() {
			err = fmt.Errorf("%w: bbolt integrity", ErrCorrupt)
		}
		return err
	})
}

func copyBolt(file, dst string) error {
	return readBolt(file, func(tx *bolt.Tx) error { return tx.CopyFile(dst, 0600) })
}
