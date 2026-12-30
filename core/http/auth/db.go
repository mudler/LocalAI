package auth

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// OpenSQLiteFile opens a SQLite file with the project settings of
// pkg/sqlitedb (WAL, busy timeout, immediate write transactions) and creates no tables. Features
// with their own tables use it when there is no shared database. It needs the
// "auth" build tag, like InitDB.
func OpenSQLiteFile(path string) (*gorm.DB, error) {
	return sqlitedb.Open(path, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
}

// postgresLockTimeout bounds how long startup waits for a PostgreSQL lock
// during schema preparation. It is fixed: nothing else in this package is
// configured through the environment.
const postgresLockTimeout = "15s"

// isLockTimeout reports whether err is PostgreSQL's lock_not_available
// (SQLSTATE 55P03), which lock_timeout raises. It asks for the SQLSTATE and
// not for the driver's error type: only the carrier may import the driver.
func isLockTimeout(err error) bool {
	var pgErr interface{ SQLState() string }
	return errors.As(err, &pgErr) && pgErr.SQLState() == "55P03"
}

// DefaultPostgresMaxConns bounds the connection pool of the PostgreSQL
// database. database/sql opens connections without limit by default, so one
// slow spell could take every slot of a server that other services share. It
// leaves room above the connections that leader locks hold for good and those
// that background jobs hold while they run.
const DefaultPostgresMaxConns = 40

// maxLockConns bounds the share of the connections that blocking advisory
// locks may use.
const maxLockConns = 10

// splitConns divides the limit between queries and blocking advisory locks.
// They have separate pools, so that callers waiting for a lock cannot take the
// connection its holder needs (see advisorylock.UseLockPool).
func splitConns(limit int) (queries, locks int) {
	locks = max(1, min(maxLockConns, limit/4))
	return max(1, limit-locks), locks
}

// Option configures InitDB.
type Option func(*options)

type options struct{ maxConns int }

// WithMaxConns limits the open connections to PostgreSQL, those of advisory
// locks included. A value below one keeps DefaultPostgresMaxConns. SQLite keeps the settings of pkg/sqlitedb.
func WithMaxConns(n int) Option {
	return func(o *options) {
		if n > 0 {
			o.maxConns = n
		}
	}
}

// InitDB initializes the auth database. If databaseURL starts with "postgres://"
// or "postgresql://", it connects to PostgreSQL; otherwise it treats the value
// as a SQLite file path (use ":memory:" for in-memory).
// SQLite support requires building with the "auth" build tag (CGO).
func InitDB(databaseURL string, opts ...Option) (*gorm.DB, error) {
	o := options{maxConns: DefaultPostgresMaxConns}
	for _, opt := range opts {
		opt(&o)
	}
	var db *gorm.DB
	var err error
	cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	isPostgres := strings.HasPrefix(databaseURL, "postgres://") || strings.HasPrefix(databaseURL, "postgresql://")
	if isPostgres {
		db, err = gorm.Open(postgres.Open(databaseURL), cfg)
	} else {
		db, err = sqlitedb.Open(databaseURL, cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open auth database: %w", err)
	}
	if isPostgres {
		sqlDB, err := db.DB()
		if err != nil {
			return nil, fmt.Errorf("failed to access auth database pool: %w", err)
		}
		queries, locks := splitConns(o.maxConns)
		sqlDB.SetMaxOpenConns(queries)
		lockDB, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: cfg.Logger})
		if err != nil {
			return nil, fmt.Errorf("failed to open the pool of the advisory locks: %w", err)
		}
		lockPool, err := lockDB.DB()
		if err != nil {
			return nil, fmt.Errorf("failed to access the pool of the advisory locks: %w", err)
		}
		lockPool.SetMaxOpenConns(locks)
		if err := advisorylock.UseLockPool(db, lockPool); err != nil {
			return nil, fmt.Errorf("failed to set the pool of the advisory locks: %w", err)
		}
	}

	// prepare runs every startup schema step: the table migrations, the
	// backfills and the index creation. On PostgreSQL it runs on one pinned
	// connection so the lock timeout covers all of it.
	prepare := func(conn *gorm.DB) error {
		if err := conn.AutoMigrate(&User{}, &Session{}, &UserAPIKey{}, &UsageRecord{}, &UserPermission{}, &InviteCode{}, &PasswordResetToken{}, &ClientPairingCode{}, &QuotaRule{}, &DataMigration{}, &FeatureDefaultOverride{}); err != nil {
			return fmt.Errorf("failed to migrate auth tables: %w", err)
		}
		// The peer-to-peer invites and devices live in the same database.
		if err := conn.AutoMigrate(p2ppair.Models()...); err != nil {
			return fmt.Errorf("failed to migrate peer-to-peer pairing tables: %w", err)
		}

		// Backfill: users created before the provider column existed have an empty
		// provider - treat them as local accounts so the UI can identify them.
		conn.Exec("UPDATE users SET provider = ? WHERE provider = '' OR provider IS NULL", ProviderLocal)

		// Backfill: pre-feature usage_records have no source column. Classify them so the
		// new per-source aggregators include them.
		if err := BackfillUsageSource(conn); err != nil {
			return fmt.Errorf("failed to backfill usage source: %w", err)
		}

		// Create composite index on users(provider, subject) for fast OAuth lookups
		if err := conn.Exec("CREATE INDEX IF NOT EXISTS idx_users_provider_subject ON users(provider, subject)").Error; err != nil {
			// Ignore error on postgres if index already exists
			if !strings.Contains(err.Error(), "already exists") {
				return fmt.Errorf("failed to create composite index: %w", err)
			}
		}
		return nil
	}

	if isPostgres {
		// A stale backend (for example after an unclean node/pod loss) can hold
		// relation locks that block DDL. Bound lock acquisition so startup fails
		// fast and retries instead of hanging silently until the liveness/startup
		// probe kills the process minutes later. The bound covers the migrations,
		// the backfills and the index creation in prepare. Other packages that run
		// their own AutoMigrate on the same database are not covered.
		err = db.Connection(func(conn *gorm.DB) error {
			if e := conn.Exec("SET lock_timeout = '" + postgresLockTimeout + "'").Error; e != nil {
				return fmt.Errorf("failed to set lock_timeout: %w", e)
			}
			mErr := prepare(conn)
			// Reset on the pinned connection before it returns to the pool.
			if e := conn.Exec("SET lock_timeout = DEFAULT").Error; e != nil && mErr == nil {
				mErr = fmt.Errorf("failed to reset lock_timeout: %w", e)
			}
			return mErr
		})
	} else {
		err = prepare(db)
	}
	if err != nil {
		if isLockTimeout(err) {
			err = fmt.Errorf("%w (waited more than %s for a database lock; another backend may hold a lock on an auth table)", err, postgresLockTimeout)
		}
		return nil, err
	}

	return db, nil
}
