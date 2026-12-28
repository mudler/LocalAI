package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The states of the worker pool, as /api/features reports them.
const (
	// WorkerPoolOn is --accept-workers=true: the pool is built at start.
	WorkerPoolOn = "on"
	// WorkerPoolAuto is --accept-workers=auto: the pool can start, and is built
	// at the first call that needs it.
	WorkerPoolAuto = "auto"
	// WorkerPoolOff is a pool that is not available.
	WorkerPoolOff = "off"
)

// The reasons that the auto mode stays off. They are short, for the UI.
const (
	WorkerPoolReasonDistributed = "distributed mode has its own workers"
	WorkerPoolReasonNoDataPath  = "no writable data path"
)

// WithAcceptWorkers makes a single-machine instance accept workers
// (--accept-workers). See ApplicationConfig.AcceptWorkers.
func WithAcceptWorkers(o *ApplicationConfig) {
	o.AcceptWorkers = true
}

// WithAcceptWorkersAuto lets a single-machine instance accept workers without a
// restart (--accept-workers=auto). See ApplicationConfig.AcceptWorkersAuto.
func WithAcceptWorkersAuto(o *ApplicationConfig) {
	o.AcceptWorkersAuto = true
}

// ParseAcceptWorkers reads the value of --accept-workers: auto, or a boolean as
// strconv.ParseBool reads it. The empty value is auto, the default.
func ParseAcceptWorkers(value string) (auto bool, on bool, err error) {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" || v == WorkerPoolAuto {
		return true, false, nil
	}
	b, perr := strconv.ParseBool(v)
	if perr != nil {
		return false, false, fmt.Errorf("--accept-workers must be auto, true or false, not %q", value)
	}
	return false, b, nil
}

// ErrAcceptWorkersWithDistributed says that the two ways to have workers were
// asked for together. Distributed mode already accepts workers, with accounts
// and PostgreSQL; the worker pool is for an instance that has neither.
var ErrAcceptWorkersWithDistributed = errors.New("--accept-workers and --distributed cannot be set together: distributed mode already accepts workers")

// ErrAcceptWorkersNeedsDataPath says that the worker pool has no place for its
// registry and its secret.
var ErrAcceptWorkersNeedsDataPath = errors.New("--accept-workers needs a data path (--data-path): the registry of the workers and the secret of the pool are kept there")

// ValidateWorkerPool reports a configuration in which the worker pool cannot
// start. It returns nil when the pool is off.
func (o *ApplicationConfig) ValidateWorkerPool() error {
	switch {
	case !o.AcceptWorkers && !o.AcceptWorkersAuto:
		return nil
	case o.Distributed.Enabled:
		return ErrAcceptWorkersWithDistributed
	case o.DataPath == "":
		return ErrAcceptWorkersNeedsDataPath
	}
	return nil
}

// WorkerPoolAutoReason says why the auto mode cannot start a pool, or returns
// an empty string when it can (or when the mode is not auto). The check reads
// the configuration and the file system, and creates nothing.
func (o *ApplicationConfig) WorkerPoolAutoReason() string {
	if o.AcceptWorkers || !o.AcceptWorkersAuto {
		return ""
	}
	switch {
	case o.Distributed.Enabled:
		return WorkerPoolReasonDistributed
	case o.DataPath == "" || !writablePath(o.DataPath):
		return WorkerPoolReasonNoDataPath
	}
	return ""
}

// writablePath reports whether a directory can be made at path, or already
// exists and its owner can write to it. It makes nothing.
func writablePath(path string) bool {
	dir, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for {
		info, err := os.Stat(dir)
		if err == nil {
			// The bit of the owner is a cheap check that does not know the
			// user or a read-only mount; the build reports what it finds.
			return info.IsDir() && info.Mode().Perm()&0o200 != 0
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// WorkerPoolEnabled reports whether this instance runs a worker pool, or can
// start one at the first call that needs it (auto): workers beside a
// single-machine application, with no distributed mode.
func (o *ApplicationConfig) WorkerPoolEnabled() bool {
	if o.AcceptWorkers {
		return !o.Distributed.Enabled
	}
	return o.AcceptWorkersAuto && o.WorkerPoolAutoReason() == ""
}

// WorkerPoolState is the state of the pool as the UI reads it: on (built at
// start), auto (built when first needed) or off.
func (o *ApplicationConfig) WorkerPoolState() string {
	switch {
	case !o.WorkerPoolEnabled():
		return WorkerPoolOff
	case o.AcceptWorkers:
		return WorkerPoolOn
	}
	return WorkerPoolAuto
}

// WorkerPoolReason says in one short string why the pool is off, or an empty
// string when it is not off for a reason that the operator can read.
func (o *ApplicationConfig) WorkerPoolReason() string {
	if o.AcceptWorkers && o.Distributed.Enabled {
		return WorkerPoolReasonDistributed
	}
	return o.WorkerPoolAutoReason()
}

// WorkerAdmissionNeedsLocalOperator reports whether only a caller on this
// machine may admit a worker: make a join token, and approve a worker that
// joined. It is so on a worker pool with authentication off: every caller is
// an administrator there, and an admitted machine receives the requests of the
// users.
//
// With authentication an administrator makes the tokens. Distributed mode
// requires authentication, so it is never concerned.
func (o *ApplicationConfig) WorkerAdmissionNeedsLocalOperator() bool {
	return o.WorkerPoolEnabled() && !o.Auth.Enabled
}
