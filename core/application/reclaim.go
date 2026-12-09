package application

import (
	"context"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/modelcollector"
	"github.com/mudler/xlog"
)

// startStorageReclaim registers the models collector, makes room before a
// model install downloads, and starts the background loop. Nothing is deleted
// until an administrator switches a category on.
//
// In distributed mode the models category is not registered: there the model
// manager deletes a model on the workers too, and a full disk on one frontend
// must not remove a model from the cluster.
func (a *Application) startStorageReclaim() {
	enf := a.reclaimer
	if enf == nil {
		return
	}
	if a.distributed == nil && a.galleryService != nil && a.backendLoader != nil {
		gs := a.galleryService
		ml := a.modelLoader
		enf.Register(modelcollector.New(modelcollector.Options{
			SystemState: a.applicationConfig.SystemState,
			Configs:     a.backendLoader,
			Usage:       a.ModelUsage(),
			Loaded: func() []string {
				var names []string
				for _, m := range ml.ListLoadedModels() {
					names = append(names, m.ID)
				}
				return names
			},
			Busy: func(name string) bool {
				return gs.HasUnfinished(func(element string) bool { return element == name })
			},
			Delete: gs.DeleteModelNow,
		}))
		gs.SetSpaceReserver(func(ctx context.Context, bytes int64) error {
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, bytes)
			return err
		})
	} else if a.distributed != nil && a.applicationConfig.ReclaimSnapshot().Models.Enabled {
		xlog.Warn("Storage reclaim of models is not available in distributed mode, the setting is ignored")
	}
	enf.Start(a.applicationConfig.Context)
}
