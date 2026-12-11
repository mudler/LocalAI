// SPDX-License-Identifier: MIT

//go:build cgo

package recovery

import _ "github.com/mattn/go-sqlite3" // the driver of the backup and the integrity check

// The SQLite driver of a build with cgo.
const (
	sqliteDriver      = "sqlite3"
	sqliteBusyTimeout = "_busy_timeout=5000"
)
