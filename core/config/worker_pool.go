package config

import "errors"

// WithAcceptWorkers makes a single-machine instance accept workers
// (--accept-workers). See ApplicationConfig.AcceptWorkers.
func WithAcceptWorkers(o *ApplicationConfig) {
	o.AcceptWorkers = true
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
	case !o.AcceptWorkers:
		return nil
	case o.Distributed.Enabled:
		return ErrAcceptWorkersWithDistributed
	case o.DataPath == "":
		return ErrAcceptWorkersNeedsDataPath
	}
	return nil
}

// WorkerPoolEnabled reports whether this instance runs a worker pool: workers
// beside a single-machine application, with no distributed mode.
func (o *ApplicationConfig) WorkerPoolEnabled() bool {
	return o.AcceptWorkers && !o.Distributed.Enabled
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
