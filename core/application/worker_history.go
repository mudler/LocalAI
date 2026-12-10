package application

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/mudler/xlog"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

// workerHistoryDBFile is the SQLite file of the worker history of a server
// with no account database, under the data path.
const workerHistoryDBFile = "worker_history.db"

// WorkerHistory reads the history of the machine that runs this server. It is
// never nil: without a store it keeps the last hour, in memory. A cluster reads
// the history of its workers from the node registry instead.
func (a *Application) WorkerHistory() *hosthistory.Service {
	if a != nil && a.localHistory != nil {
		return a.localHistory
	}
	return hosthistory.NewService(hosttelemetry.Local(), nil, nil)
}

// workerHistoryDB is the database of the history: the shared database in a
// cluster or when authentication keeps one, otherwise a SQLite file of its own
// under the data path. The second result closes a database opened here.
func (a *Application) workerHistoryDB() (*gorm.DB, func(), error) {
	if a.authDB != nil {
		return a.authDB, func() {}, nil
	}
	dataPath := a.applicationConfig.DataPath
	if dataPath == "" {
		return nil, nil, errors.New("no database and no data path to keep it in")
	}
	db, err := auth.OpenSQLiteFile(filepath.Join(dataPath, workerHistoryDBFile))
	if err != nil {
		return nil, nil, err
	}
	return db, func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}, nil
}

// startWorkerHistory writes the telemetry history to the database: the machine
// of this server in single mode, the workers in distributed mode.
//
// Distributed mode: the readings are in the memory of each frontend, which is
// given the observations of all of them, and one frontend (the holder of an
// advisory lock) writes them to the shared database. See
// docs/content/administration/distributed-mode.md.
//
// A failure to start is logged and leaves the history of the last hour only.
func (a *Application) startWorkerHistory() {
	cfg := a.applicationConfig
	// An embedder that turned usage statistics off wants no counters on disk.
	if cfg.DisableStats {
		return
	}
	hub := hosttelemetry.Local()
	if a.IsDistributed() {
		hub = a.distributed.Registry.Telemetry()
	}
	db, closeDB, err := a.workerHistoryDB()
	if err != nil {
		xlog.Warn("The worker history keeps the last hour only", "error", err)
		return
	}
	store, err := hosthistory.NewStore(cfg.Context, db)
	if err != nil {
		closeDB()
		xlog.Warn("The worker history keeps the last hour only", "error", err)
		return
	}
	opts := hosthistory.RecorderOptions{Hub: hub, Store: store, Retention: cfg.EffectiveWorkerHistoryRetention}
	var lock *advisorylock.HeldLock
	service := hosthistory.NewService(hub, store, nil)
	if a.IsDistributed() {
		lock = advisorylock.NewHeldLock(db, advisorylock.KeyWorkerHistory)
		opts.Lead = func(ctx context.Context) bool {
			if lock.Held() && lock.Verify(ctx) {
				return true
			}
			ok, err := lock.TryAcquire(ctx)
			if err != nil {
				xlog.Warn("Could not take the lock of the worker history", "error", err)
			}
			return ok
		}
		a.distributed.Registry.SetHistory(service)
	} else {
		a.localHistory = service
	}
	rec := hosthistory.NewRecorder(opts)
	ctx, stop := context.WithCancel(cfg.Context)
	done := make(chan struct{})
	go func() {
		defer close(done)
		rec.Run(ctx)
	}()
	a.workerHistoryStop = sync.OnceFunc(func() {
		stop()
		<-done
		rec.Close()
		if lock != nil {
			lock.Close()
		}
		closeDB()
	})
}

func (a *Application) stopWorkerHistory() {
	if a.workerHistoryStop != nil {
		a.workerHistoryStop()
	}
}
