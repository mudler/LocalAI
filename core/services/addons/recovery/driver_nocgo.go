// SPDX-License-Identifier: MIT

//go:build !cgo

package recovery

// Without cgo, use the same pure-Go driver as the core databases for backup
// and integrity checks.
import _ "modernc.org/sqlite"

const (
	sqliteDriver      = "sqlite"
	sqliteBusyTimeout = "_pragma=busy_timeout(5000)"
)
