// Package gormstore is a workspace.Store on a GORM database (SQLite or
// PostgreSQL) and a blob.Store.
//
// The database keeps the tree of nodes, the journal of operations, the change
// sets and the grants. The bytes of files live in the blob store, named by
// their SHA-256, so they can sit on a local disk or in an object store that
// every frontend of a cluster shares. Nothing is hard-deleted: a delete sets a
// tombstone and undo writes a new change set.
//
// The SQL is the same for both databases except for the few places that the
// dialect type below hides: placeholders, ids of inserted rows and the table
// definitions.
package gormstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"

	. "github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// rootID is the node ID of the root folder.
const rootID = 1

// Options configures a Store.
type Options struct {
	// Admin is the principal that manages grants. It has write access to
	// every node. Empty means no admin: Grant and Revoke always fail.
	Admin string
	// BlobGrace is how long a purge waits before it removes a blob that
	// nothing refers to, so that an upload of the same bytes in flight keeps
	// them. Zero means two minutes; a negative value removes at once.
	BlobGrace time.Duration
	// MaxFileSize limits each file in bytes. Zero means no limit.
	MaxFileSize int64
	// Now returns the time recorded in change sets. Nil means time.Now.
	Now func() time.Time
	// AcceptBlobBackend lets VerifyBlobVolume record a new blob backend after
	// a planned move of the blobs: when it names the backend of this node
	// (BlobBackendFilesystem or BlobBackendObjectStore) and the database
	// records the other one, the database is changed to this backend instead
	// of refusing the node. Empty means no switch is accepted.
	AcceptBlobBackend string
	// Gate hides children of one folder per principal (see ChildGate). Nil
	// hides nothing.
	Gate *ChildGate
}

// Workspace is a workspace.Store.
type Workspace struct {
	db               *conn
	blobs            blob.Store
	held             HeldBlobs // see KeepBlobs
	admin            string
	maxSize          int64
	now              func() time.Time
	grace            time.Duration
	sharedFilesystem bool
	acceptBackend    string
	life             context.Context // ends the removals that wait for their grace
	endLife          context.CancelFunc
	trashRepair      atomic.Bool
	gate             *ChildGate
	gateSegs         []string // the path segments of gate.Folder
}

var (
	_ Store       = (*Workspace)(nil)
	_ GrantLister = (*Workspace)(nil)
	_ Purger      = (*Workspace)(nil)
)

// New returns a Store on db and creates its tables. db must be SQLite or
// PostgreSQL.
func New(db *gorm.DB, blobs blob.Store, o Options) (*Workspace, error) {
	if db == nil || blobs == nil {
		return nil, errors.New("workspace: a database and a blob store are required")
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	var d dialect
	switch db.Dialector.Name() {
	case "sqlite":
		d = sqliteDialect
	case "postgres":
		d = postgresDialect
	default:
		return nil, fmt.Errorf("workspace: database %q is not supported", db.Dialector.Name())
	}
	c := &conn{DB: raw, d: d}
	if err := migrate(context.Background(), c); err != nil {
		return nil, err
	}
	var gateSegs []string
	if o.Gate != nil {
		segs, err := splitPath(o.Gate.Folder)
		if err != nil || len(segs) == 0 || o.Gate.Allow == nil {
			return nil, fmt.Errorf("%w: the gate needs a folder below the root and an Allow function", ErrInvalid)
		}
		gateSegs = segs
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	fs, direct := blobs.(blob.Filesystem)
	life, endLife := context.WithCancel(context.Background())
	s := &Workspace{db: c, blobs: blobs, admin: o.Admin, maxSize: o.MaxFileSize, now: now, grace: o.BlobGrace, sharedFilesystem: direct && fs.IsFilesystem() && d.name == "postgres", acceptBackend: o.AcceptBlobBackend, life: life, endLife: endLife, gate: o.Gate, gateSegs: gateSegs}
	_, caughtUp, err := trashState(life, c)
	if err != nil {
		endLife()
		return nil, err
	}
	if !caughtUp {
		s.scheduleTrashRepair()
	}
	return s, nil
}

// Close ends the blob removals that still wait for their grace. It does not
// close the database, which the caller owns. The blobs stay; a later purge
// finds them again.
func (s *Workspace) Close() error {
	s.endLife()
	return nil
}

// limit returns the smaller non-zero of the store limit and a per-call limit.
func (s *Workspace) limit(perCall int64) int64 {
	switch {
	case s.maxSize == 0:
		return perCall
	case perCall == 0 || perCall > s.maxSize:
		return s.maxSize
	default:
		return perCall
	}
}

// kindFor returns the change set kind for a call by a.
func (s *Workspace) kindFor(a Actor) ChangeSetKind {
	if a.ChatID != "" {
		return ChangeAgent
	}
	return ChangeUser
}

func principals(a Actor) []string { return a.Principals() }
func label(a Actor) string        { return a.Label() }

var (
	cleanName    = CleanName
	splitPath    = SplitPath
	joinPath     = JoinPath
	conflictName = ConflictName
	foldName     = FoldName
	joinChild    = JoinChild
)

// dialect holds what differs between the databases.
type dialect struct {
	name string
	// idColumn is the definition of an integer primary key that the database fills in.
	idColumn string
}

var (
	sqliteDialect   = dialect{name: "sqlite", idColumn: "INTEGER PRIMARY KEY"}
	postgresDialect = dialect{name: "postgres", idColumn: "BIGSERIAL PRIMARY KEY"}
)

// conn is a database handle that writes placeholders the way its database
// wants them. It satisfies querier.
type conn struct {
	*sql.DB
	d dialect
}

// rebind turns the "?" placeholders of a query into "$1", "$2" for PostgreSQL.
func (d dialect) rebind(q string) string {
	if d.name != "postgres" {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (c *conn) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return c.DB.ExecContext(ctx, c.d.rebind(q), args...)
}

func (c *conn) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return c.DB.QueryContext(ctx, c.d.rebind(q), args...)
}

func (c *conn) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return c.DB.QueryRowContext(ctx, c.d.rebind(q), args...)
}

// tx is an open database transaction with the same rebinding.
type tx struct {
	*sql.Tx
	d dialect
}

func (c *conn) BeginTx(ctx context.Context) (*tx, error) {
	return c.begin(ctx, nil)
}

// beginRead pins path resolution, permission checks, and totals to one snapshot.
func (c *conn) beginRead(ctx context.Context) (*tx, error) {
	opts := &sql.TxOptions{ReadOnly: true}
	if c.d.name == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	return c.begin(ctx, opts)
}

func (c *conn) begin(ctx context.Context, opts *sql.TxOptions) (*tx, error) {
	t, err := c.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &tx{Tx: t, d: c.d}, nil
}

func (t *tx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, t.d.rebind(q), args...)
}

func (t *tx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, t.d.rebind(q), args...)
}

func (t *tx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return t.Tx.QueryRowContext(ctx, t.d.rebind(q), args...)
}

// mapUnique turns a unique-index violation of either database into ErrExists.
func mapUnique(err error) error {
	if err == nil {
		return nil
	}
	m := err.Error()
	if strings.Contains(m, "UNIQUE constraint failed") || strings.Contains(m, "duplicate key value") || strings.Contains(m, "SQLSTATE 23505") {
		return ErrExists
	}
	return err
}

// ErrVolumeMismatch means this node does not see the blob volume that the
// database was set up with.
var ErrVolumeMismatch = errors.New("workspace: the blob folder is not the one the database expects")

// ErrBackendMismatch means this node's blob backend (filesystem or object
// store) does not match the backend recorded in the database.
var ErrBackendMismatch = errors.New("workspace: the blob backend does not match the database")

const (
	volumeKey  = "blob_volume"
	backendKey = "blob_backend"
)

// The blob backends that the database records.
const (
	BlobBackendFilesystem  = "filesystem"
	BlobBackendObjectStore = "objectstore"
)

func (s *Workspace) blobBackend() string {
	if fs, ok := s.blobs.(blob.Filesystem); ok && fs.IsFilesystem() {
		return BlobBackendFilesystem
	}
	return BlobBackendObjectStore
}

// VerifyBlobVolume checks that this node uses the same blob backend (filesystem
// or object store) as the database and, on a shared filesystem, that it sees
// the same blob folder as the other nodes of the database. The first node to
// start records the backend (and, for a shared filesystem, gives the folder a
// random identity and records it in the database); every node compares against
// what is stored. A mismatched backend or unshared volume would make files
// written through one frontend look missing on another.
func (s *Workspace) VerifyBlobVolume(ctx context.Context) error {
	if err := s.verifyBlobBackend(ctx); err != nil {
		return err
	}
	vol, ok := s.blobs.(blob.Volume)
	if !s.sharedFilesystem || !ok {
		return nil
	}
	fileID, err := vol.ReadVolumeID(ctx)
	if err != nil {
		return err
	}
	dbID, err := s.volumeID(ctx)
	if err != nil {
		return err
	}
	if fileID == "" && dbID == "" {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		if err := vol.WriteVolumeID(ctx, hex.EncodeToString(raw[:])); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if fileID, err = vol.ReadVolumeID(ctx); err != nil {
			return err
		}
	}
	if dbID == "" && fileID != "" {
		// Several nodes may race here; the first insert wins and the others
		// read it back below.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, volumeKey, fileID); err != nil {
			return err
		}
		if dbID, err = s.volumeID(ctx); err != nil {
			return err
		}
	}
	if fileID != dbID {
		if fileID == "" {
			return fmt.Errorf("%w: it has no identity file, so it is another or an emptied folder; every node must mount the same blob folder", ErrVolumeMismatch)
		}
		return fmt.Errorf("%w: its identity differs from the database; every node must mount the same blob folder", ErrVolumeMismatch)
	}
	return nil
}

// verifyBlobBackend compares the blob backend of this node with the one the
// database records. It writes to the database only when there is no record
// yet, or when AcceptBlobBackend accepts a switch, so a normal start only
// reads.
func (s *Workspace) verifyBlobBackend(ctx context.Context) error {
	want := s.blobBackend()
	got, err := s.metaValue(ctx, backendKey)
	if err != nil {
		return err
	}
	if got == "" {
		// A database set up before the backend was recorded may already
		// carry the identity of a shared blob folder. That means filesystem,
		// so an object-store node cannot attach to it silently.
		volID, err := s.metaValue(ctx, volumeKey)
		if err != nil {
			return err
		}
		if volID != "" {
			got = BlobBackendFilesystem
		}
	}
	if got == "" {
		// Several nodes may race here; the first insert wins and the others
		// read it back.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, backendKey, want); err != nil {
			return err
		}
		if got, err = s.metaValue(ctx, backendKey); err != nil {
			return err
		}
	}
	if got == want {
		if s.acceptBackend != "" {
			xlog.Warn("The database already uses this blob backend; remove the setting that accepts a backend switch", "backend", want)
		}
		return nil
	}
	if s.acceptBackend == want {
		return s.switchBlobBackend(ctx, got, want)
	}
	return fmt.Errorf("%w: the database uses %q and this node uses %q; every node must use the same blob backend. After you move the blobs to %q on purpose, start one node once with LOCALAI_STORAGE_ACCEPT_BLOB_BACKEND=%s", ErrBackendMismatch, got, want, want, want)
}

// switchBlobBackend records a new blob backend after a planned move. The
// identity of the old blob folder is removed first: it belongs to the old
// backend, and a filesystem backend names its new folder on this start. If
// the second statement fails, the next start with the same setting does it
// again.
func (s *Workspace) switchBlobBackend(ctx context.Context, from, to string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM studio_ws_meta WHERE key = ?`, volumeKey); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, backendKey, to); err != nil {
		return err
	}
	xlog.Warn("Accepted a blob backend switch: the database now uses the backend of this node. Files that were not moved to it are missing", "from", from, "to", to)
	return nil
}

func (s *Workspace) volumeID(ctx context.Context) (string, error) {
	return s.metaValue(ctx, volumeKey)
}

func (s *Workspace) metaValue(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM studio_ws_meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}
