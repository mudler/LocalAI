package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/xlog"
)

// ErrWorkerPoolOff says that this instance has no worker pool and cannot make
// one: the option is off, the instance is distributed, or the auto mode has no
// writable data path.
var ErrWorkerPoolOff = errors.New("the worker pool is not available on this instance")

var errWorkerPoolClosed = errors.New("the application is shutting down")

// startWorkerPool starts the worker pool of a single-machine instance as the
// option says.
//
//   - true builds the pool now, and a failure stops the start.
//   - auto builds nothing: no file is made and no secret is created. The pool
//     is built at the first call that needs it (EnsureWorkers). The one
//     exception is a data path that already holds a registry: the workers of
//     an earlier run reconnect on their own, and the pool must be there to
//     take them, so it is built at start. A failure there is logged and the
//     pool is built again at the first call.
//   - false builds nothing.
func (a *Application) startWorkerPool() error {
	cfg := a.applicationConfig
	switch {
	case cfg.AcceptWorkers:
		a.workersMu.Lock()
		defer a.workersMu.Unlock()
		_, err := a.buildWorkers()
		return err
	case cfg.WorkerPoolState() == config.WorkerPoolAuto && workerPoolHasRegistry(cfg):
		if _, err := a.EnsureWorkers(); err != nil {
			xlog.Warn("The worker pool of an earlier run did not start; it is built again at the first call that needs it", "error", err)
		}
	}
	return nil
}

// workerPoolHasRegistry reports whether the data path holds the registry of a
// pool that ran before.
func workerPoolHasRegistry(cfg *config.ApplicationConfig) bool {
	if cfg.DataPath == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(cfg.DataPath, workerPoolDBFile))
	return err == nil
}

// EnsureWorkers returns the worker pool, and builds it first when this
// instance runs in auto mode and no call needed it yet. Calls at the same time
// build it once: the others wait for the build and take its result.
//
// A failed build is not kept. The next call builds again, so a cause that
// goes away (a full disk, a read-only mount that was fixed) needs no restart.
// A build that fails again for a cause that stays costs one failed attempt per
// call, and the attempts leave no half-made state: initWorkerPool closes what
// it opened, and the secret file that an attempt made is read by the next one.
//
// It returns ErrWorkerPoolOff on an instance that cannot have a pool.
func (a *Application) EnsureWorkers() (*WorkerPool, error) {
	if p := a.Workers(); p != nil {
		return p, nil
	}
	if a.distributed != nil || !a.applicationConfig.WorkerPoolEnabled() {
		return nil, ErrWorkerPoolOff
	}
	a.workersMu.Lock()
	defer a.workersMu.Unlock()
	if p := a.Workers(); p != nil {
		return p, nil
	}
	if a.workersClose {
		return nil, errWorkerPoolClosed
	}
	pool, err := a.buildWorkers()
	a.workersErr = err
	if err != nil {
		return nil, err
	}
	return pool, nil
}

// buildWorkers builds the pool and connects it to the application. The caller
// holds workersMu, or runs before the application serves.
func (a *Application) buildWorkers() (*WorkerPool, error) {
	cfg := a.applicationConfig
	pool, err := initWorkerPool(cfg, a.ModelConfigLoader(),
		&failoverPinnedResolver{base: a.ModelConfigLoader(), fm: a.failoverManager})
	if err != nil || pool == nil {
		return nil, err
	}
	ctx := cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}
	// Before the router of the pool sees a request.
	a.resyncPoolRevisions(ctx, pool)
	a.attachWorkerPool(pool)
	hookLoadOutcomes(a.loadOutcomes, pool.Router)
	a.workers.Store(pool)
	pool.Start(ctx)
	return pool, nil
}

// WorkerPoolStatus is the state of the worker pool for the UI: on (built at
// start), auto (built when first needed) or off, and a short reason when it is
// off, or when the last build of an auto pool failed.
func (a *Application) WorkerPoolStatus() (state, reason string) {
	cfg := a.applicationConfig
	state, reason = cfg.WorkerPoolState(), cfg.WorkerPoolReason()
	if a.distributed != nil {
		return config.WorkerPoolOff, config.WorkerPoolReasonDistributed
	}
	if state == config.WorkerPoolAuto && a.Workers() == nil {
		a.workersMu.Lock()
		failed := a.workersErr != nil
		a.workersMu.Unlock()
		if failed {
			reason = "the last start of the worker pool failed; see the server log"
		}
	}
	return state, reason
}

// shutdownWorkers stops the pool when it was built. It is safe when it never
// was, and no build starts after it.
func (a *Application) shutdownWorkers() {
	a.workersMu.Lock()
	a.workersClose = true
	pool := a.workers.Load()
	a.workersMu.Unlock()
	pool.Shutdown()
}
