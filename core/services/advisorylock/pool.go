package advisorylock

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"gorm.io/gorm"
)

// lockPoolPlugin is the name under which a database keeps its lock pool.
const lockPoolPlugin = "localai:advisorylock-pool"

// lockPool is the connection pool of the blocking locks of one database. GORM
// keeps it with the database, so every session of that database finds it.
type lockPool struct{ db *sql.DB }

func (lockPool) Name() string              { return lockPoolPlugin }
func (lockPool) Initialize(*gorm.DB) error { return nil }

// UseLockPool makes WithLockCtx take its connections from pool instead of the
// pool of db. A database whose pool is limited needs this: a waiter keeps a
// connection until it has the lock, and the holder usually queries db to finish
// its work. With one limited pool the waiters can take every connection, and
// then the holder never ends.
func UseLockPool(db *gorm.DB, pool *sql.DB) error {
	return db.Use(lockPool{db: pool})
}

// CloseLockPool closes the pool that UseLockPool set, if any.
func CloseLockPool(db *gorm.DB) error {
	if p, ok := db.Plugins[lockPoolPlugin].(lockPool); ok {
		return p.db.Close()
	}
	return nil
}

// blockingPool returns the pool the blocking locks of db take connections from.
func blockingPool(db *gorm.DB) (*sql.DB, error) {
	if p, ok := db.Plugins[lockPoolPlugin].(lockPool); ok {
		return p.db, nil
	}
	return db.DB()
}

// gateKey names one lock of one database in this process.
type gateKey struct {
	pool *sql.DB
	key  int64
}

// gate lets one caller of this process at a time wait for a lock in the
// database, so that the others need no connection while they wait.
type gate struct {
	slot  chan struct{}
	users int // holders and waiters; the gate is dropped when none is left
}

var (
	gatesMu sync.Mutex
	gates   = map[gateKey]*gate{}
)

// enterGate waits for the turn of the caller and returns what ends it. It
// gives up when ctx ends or after budget.
func enterGate(ctx context.Context, k gateKey, budget time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gatesMu.Lock()
	g := gates[k]
	if g == nil {
		g = &gate{slot: make(chan struct{}, 1)}
		gates[k] = g
	}
	g.users++
	gatesMu.Unlock()
	leave := func() {
		gatesMu.Lock()
		defer gatesMu.Unlock()
		if g.users--; g.users == 0 {
			delete(gates, k)
		}
	}

	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case g.slot <- struct{}{}:
		return func() { <-g.slot; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	case <-timer.C:
		leave()
		return nil, fmt.Errorf("advisorylock: lock %d was not free within %s", k.key, budget)
	}
}
