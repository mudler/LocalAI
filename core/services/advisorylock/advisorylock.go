package advisorylock

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/pkg/dbdialect"
)

// advisoryLockWaitBackstop bounds, server-side, how long we will wait to
// acquire a blocking advisory lock when the caller's context carries no
// deadline (e.g. a startup schema migration using context.Background()). It
// only exists so such a caller cannot hang forever behind a holder whose
// session never releases the lock; it is far longer than any legitimate
// guarded section. A var (not const) so tests can shrink it.
var advisoryLockWaitBackstop = 30 * time.Minute

// advisoryLockTimeoutMargin is added to a context's remaining budget when
// deriving the server-side lock_timeout, so the Go context's own (cleaner)
// cancellation fires first and the server bound is only ever a backstop.
const advisoryLockTimeoutMargin = 30 * time.Second

// advisoryLockWaitBudget returns the server-side lock_timeout to use for a
// blocking acquire: the caller context's remaining time plus a margin (so the
// Go context still governs), or the backstop when the context has no deadline.
// Never returns zero - "wait forever" must not be possible.
func advisoryLockWaitBudget(ctx context.Context) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		budget := time.Until(dl) + advisoryLockTimeoutMargin
		if budget < time.Second {
			budget = time.Second
		}
		return budget
	}
	return advisoryLockWaitBackstop
}

// localLocks holds one buffered channel (capacity 1) per lock key, used as an
// in-process mutex for non-PostgreSQL dialects (SQLite). A SQLite auth DB is
// effectively single-process, so serializing guarded sections within this
// process is sufficient - we cannot and need not coordinate across processes
// the way a PostgreSQL advisory lock does.
var (
	localLocksMu sync.Mutex
	localLocks   = map[int64]chan struct{}{}
)

// localLockChan returns the per-key buffered channel, creating it on first use.
func localLockChan(key int64) chan struct{} {
	localLocksMu.Lock()
	defer localLocksMu.Unlock()
	ch, ok := localLocks[key]
	if !ok {
		ch = make(chan struct{}, 1)
		localLocks[key] = ch
	}
	return ch
}

// TryWithLockCtx attempts to acquire a lock and run fn without blocking.
// Returns (true, nil) if the lock was acquired and fn executed, (false, nil) if
// the lock was already held, or (false, error) on failure.
//
// On PostgreSQL it uses pg_try_advisory_lock (cross-process). On other dialects
// (SQLite) it uses a non-blocking in-process lock keyed by key.
func TryWithLockCtx(ctx context.Context, db *gorm.DB, key int64, fn func() error) (bool, error) {
	if !dbdialect.IsPostgres(db) {
		ch := localLockChan(key)
		select {
		case ch <- struct{}{}:
			defer func() { <-ch }()
			return true, fn()
		default:
			return false, nil
		}
	}

	sqlDB, err := db.DB()
	if err != nil {
		return false, fmt.Errorf("get sql.DB: %w", err)
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("advisory lock conn: %w", err)
	}
	defer conn.Close()

	var acquired bool
	if err := conn.QueryRowContext(ctx,
		"SELECT pg_try_advisory_lock($1)", key).Scan(&acquired); err != nil {
		return false, fmt.Errorf("pg_try_advisory_lock: %w", err)
	}
	if !acquired {
		return false, nil
	}
	// Always unlock, even if context is cancelled (use Background for cleanup)
	defer conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", key)

	return true, fn()
}

// KeyFromUUID converts a UUID (as [16]byte) to a lock key via FNV-1a hashing.
func KeyFromUUID(b [16]byte) int64 {
	h := fnv.New64a()
	_, _ = h.Write(b[:]) // hash.Hash.Write never returns an error
	return int64(h.Sum64()>>1) | 0x100000000
}

// KeyFromString converts an arbitrary string to an advisory lock key via FNV-1a hashing.
func KeyFromString(s string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s)) // hash.Hash.Write never returns an error
	return int64(h.Sum64()>>1) | 0x100000000
}

// WithLockCtx acquires a lock for key, runs fn, then releases it, respecting
// context cancellation. If ctx is cancelled while waiting for the lock, the
// function returns ctx.Err().
//
// On PostgreSQL it uses pg_advisory_lock (cross-process). On other dialects
// (SQLite) it falls back to a blocking in-process lock keyed by key, which is
// sufficient because a SQLite auth DB is effectively single-process.
//
// The connection of the lock comes from the lock pool of db when it has one
// (see UseLockPool). fn may use db, and may take another lock.
func WithLockCtx(ctx context.Context, db *gorm.DB, key int64, fn func() error) error {
	if !dbdialect.IsPostgres(db) {
		// Honor an already-cancelled context before attempting acquisition:
		// select picks a ready case at random, so without this an already-free
		// lock could be taken despite a cancelled ctx.
		if err := ctx.Err(); err != nil {
			return err
		}
		ch := localLockChan(key)
		select {
		case ch <- struct{}{}:
			defer func() { <-ch }()
			return fn()
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	sqlDB, err := blockingPool(db)
	if err != nil {
		return fmt.Errorf("advisorylock: getting sql.DB: %w", err)
	}
	// Callers of this process wait for each other here, without a connection.
	leave, err := enterGate(ctx, gateKey{pool: sqlDB, key: key}, advisoryLockWaitBudget(ctx))
	if err != nil {
		return err
	}
	defer leave()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("advisorylock: getting connection: %w", err)
	}
	defer conn.Close()

	// Override any deployment-wide lock_timeout on this dedicated connection.
	// Operators commonly set a short global lock_timeout (on the role or
	// database) to bound ordinary row-lock waits. Applied to the blocking
	// pg_advisory_lock below, it aborts the wait with SQLSTATE 55P03 and turns
	// LocalAI's intentional cross-replica "wait your turn, then re-check"
	// coordination into a hard error for the caller (e.g. a chat request that
	// just wanted to reuse a model another replica is loading).
	//
	// We do NOT disable it outright (lock_timeout = 0 would wait forever, which
	// is unsafe for the schema-migration callers that pass context.Background()).
	// Instead we set a bound derived from the caller's context: its remaining
	// budget plus a margin so the Go context's cancellation wins with a clean
	// error, or a finite backstop when the context has no deadline.
	waitBudget := advisoryLockWaitBudget(ctx)
	if _, err := conn.ExecContext(ctx,
		fmt.Sprintf("SET lock_timeout = %d", waitBudget.Milliseconds())); err != nil {
		return fmt.Errorf("advisorylock: setting lock_timeout: %w", err)
	}
	// Restore the session default before this pooled connection is reused.
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET lock_timeout") }()

	// statement_timeout aborts the same blocking pg_advisory_lock() call
	// independently of lock_timeout, with SQLSTATE 57014. Deployments that set a
	// short statement_timeout on the role (60s is a common default) would
	// otherwise kill every waiter regardless of the lock_timeout override above.
	if _, err := conn.ExecContext(ctx,
		fmt.Sprintf("SET statement_timeout = %d", waitBudget.Milliseconds())); err != nil {
		return fmt.Errorf("advisorylock: setting statement_timeout: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET statement_timeout") }()

	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return fmt.Errorf("advisorylock: acquiring lock %d: %w", key, err)
	}
	// Always release the lock, even if ctx is cancelled
	defer conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", key)

	return fn()
}
