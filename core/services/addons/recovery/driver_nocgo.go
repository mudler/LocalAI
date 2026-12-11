// SPDX-License-Identifier: MIT

//go:build !cgo

package recovery

// The driver of the backup and the integrity check when there is no cgo, as in
// the released server binaries. It registers "sqlite", as modernc.org/sqlite
// does, so that package must not be imported next to it.
//
// Its SQLite is 3.41, older than the one of a build with cgo. A database whose
// schema needs a later release (for example concat(), octet_length() or JSONB)
// cannot be backed up or verified by such a binary.
import _ "github.com/glebarez/go-sqlite"

const (
	sqliteDriver      = "sqlite"
	sqliteBusyTimeout = "_pragma=busy_timeout(5000)"
)
