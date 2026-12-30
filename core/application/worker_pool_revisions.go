package application

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// singleMachineRevisions is the revision lifecycle of an instance that is not
// distributed. It looks for the worker pool at each change, because the routes
// that hold this lifecycle are mounted before an auto pool is built.
type singleMachineRevisions struct{ app *Application }

func (l singleMachineRevisions) ApplyConfigRevisions(ctx context.Context, transitions []modeladmin.ModelRevisionTransition) (int, error) {
	if pool := l.app.Workers(); pool != nil {
		return l.app.poolRevisionLifecycle(pool).ApplyConfigRevisions(ctx, transitions)
	}
	return modeladmin.NewLocalModelRevisionLifecycle(l.app.ModelLoader()).ApplyConfigRevisions(ctx, transitions)
}

// poolRevisionLifecycle publishes a config change to the registry of the pool,
// then stops the model on this machine. The router of the pool checks the
// revision of every request, also while no worker is connected.
func (a *Application) poolRevisionLifecycle(pool *WorkerPool) modeladmin.ModelRevisionLifecycle {
	return modeladmin.NewDistributedModelRevisionLifecycle(pool.Registry, pool.ModelCleanup).
		WithLocalCopies(thisMachineCopies{a.ModelLoader()})
}

// thisMachineCopies stops a model the way an instance with no pool does,
// unload hooks included. A model that does not run is not a failed stop.
type thisMachineCopies struct{ loader *model.ModelLoader }

func (c thisMachineCopies) StopLocalCopy(name string) error {
	if err := c.loader.ShutdownModel(name); err != nil && !errors.Is(err, model.ErrModelNotFound) {
		return err
	}
	return nil
}

// resyncPoolRevisions makes the registry of the pool agree with the configs
// this instance serves. The registry is a file that outlives the process, so a
// config that changed while the pool did not run, or in a version that did not
// publish the change, would keep its model refused after every restart.
//
// It does nothing before the model configs are loaded: a pool that is built at
// start is built earlier than that, and the start calls this again.
func (a *Application) resyncPoolRevisions(ctx context.Context, pool *WorkerPool) {
	loader := a.ModelConfigLoader()
	if pool == nil || loader == nil || len(loader.GetAllModelsConfigs()) == 0 {
		return
	}
	store := modeladmin.NewRevisionStore(pool.Registry, a.poolRevisionLifecycle(pool))
	if err := modeladmin.ResyncModelConfigRevisions(ctx, loader, a.ApplicationConfig(), store); err != nil {
		xlog.Warn("Failed to resync the model config revisions of the worker pool", "error", err)
	}
}
