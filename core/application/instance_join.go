package application

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/instancejoin"
	"github.com/mudler/LocalAI/core/services/worker"
	"github.com/mudler/xlog"
)

// startInstanceJoin builds the service that lets this instance join another
// one as a worker (Settings, Join another instance), and joins again the
// instance that it joined before a restart.
//
// It needs a data path, where the join and the identity of the instance live.
// An instance in distributed mode has none: its backends run on its workers,
// and it has no single process to lend.
func (a *Application) startInstanceJoin() {
	cfg := a.applicationConfig
	if a.distributed != nil || cfg.DataPath == "" {
		return
	}
	self, err := instancejoin.Identity(cfg.DataPath)
	if err != nil {
		xlog.Warn("This instance cannot join another one: it has no identity", "error", err)
		return
	}
	a.instanceIdentity = self
	base := worker.EmbeddedSettings{
		RequireBackendIntegrity:   cfg.RequireBackendIntegrity,
		PreferDevelopmentBackends: cfg.PreferDevelopmentBackends,
		DisableBackendInstall:     cfg.DisableBackendInstall,
		BackendGalleries:          "[]",
	}
	if cfg.SystemState != nil {
		base.BackendsPath = cfg.SystemState.Backend.BackendsPath
		base.BackendsSystemPath = cfg.SystemState.Backend.BackendsSystemPath
	}
	if raw, err := json.Marshal(cfg.BackendGalleries); err == nil && cfg.BackendGalleries != nil {
		base.BackendGalleries = string(raw)
	}
	m := instancejoin.New(instancejoin.Options{
		DataPath: cfg.DataPath,
		Self:     self,
		Base:     base,
		IsWorker: a.hasInstanceWorker,
	})
	ctx := cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if err := m.Start(ctx); err != nil {
		xlog.Warn("The join of this instance could not be read; join again from Settings", "error", err)
	}
	a.instanceJoin = m
}

// InstanceJoin returns the join of this instance to another one, or nil when
// this instance cannot join (distributed mode, no data path).
func (a *Application) InstanceJoin() *instancejoin.Manager { return a.instanceJoin }

// InstanceIdentity returns the ID of this instance that the share links and
// the loop checks use, or empty when it has none.
func (a *Application) InstanceIdentity() string { return a.instanceIdentity }

// hasInstanceWorker reports whether the instance with that ID is a worker of
// the worker pool of this instance. A pool that was never built has no worker.
func (a *Application) hasInstanceWorker(ctx context.Context, instance string) bool {
	pool := a.Workers()
	if pool == nil || instance == "" {
		return false
	}
	labels, err := pool.Registry.GetAllNodeLabelsMap(ctx)
	if err != nil {
		xlog.Warn("Could not read the labels of the workers for the loop check", "error", err)
		// Refusing is the safe answer: a loop would serve models back and
		// forth between the two instances.
		return true
	}
	for _, l := range labels {
		if l[instancejoin.LabelInstance] == instance {
			return true
		}
	}
	return false
}

// stopInstanceJoin stops the worker of the join, which drains this node on the
// other instance. The join is kept for the next start.
func (a *Application) stopInstanceJoin() {
	if a.instanceJoin != nil {
		a.instanceJoin.Close()
	}
}
