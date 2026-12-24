package application

import (
	"context"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/collectors"
	"github.com/mudler/LocalAI/core/services/reclaim/modelcollector"
	"github.com/mudler/xlog"
)

// startStorageReclaim registers the models and outputs collectors, makes room
// before a model install downloads, and starts the background loop. Nothing is
// deleted until an administrator switches a category on.
//
// In distributed mode the models category is not registered: there the model
// manager deletes a model on the workers too, and a full disk on one frontend
// must not remove a model from the cluster. The outputs category stays: the
// generated files live on the disk of each frontend.
func (a *Application) startStorageReclaim() {
	enf := a.reclaimer
	if enf == nil {
		return
	}
	if a.distributed == nil && a.galleryService != nil && a.backendLoader != nil {
		gs := a.galleryService
		enf.Register(modelcollector.New(a.modelCollectorOptions()))
		gs.SetSpaceReserver(func(ctx context.Context, bytes int64) error {
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, bytes)
			return err
		})
		gs.SetSpaceReserverGate(func() bool { return enf.Enabled(reclaim.CategoryModels) })
	} else if a.distributed != nil && a.applicationConfig.ReclaimSnapshot().Models.Enabled {
		xlog.Warn("Storage reclaim of models is enabled but is not available in distributed mode, because deleting a model there also removes it from the workers. The setting is ignored and no model is deleted")
	}
	// Every generator writes below the generated content directory, so one
	// collector over it covers audio, images, video and 3D files. It deletes
	// old files it finds there, so a directory that also holds models, data or
	// settings must never be one.
	if dirs := collectors.GeneratedDirs(a.applicationConfig.GeneratedContentDir); len(dirs) > 0 {
		if err := checkGeneratedDir(a.applicationConfig, dirs[0]); err != nil {
			xlog.Error("Storage reclaim of generated files is not available: " + err.Error() + ". Use a directory of its own for --generated-content-path")
		} else {
			enf.Register(collectors.NewOutputs(dirs))
		}
	}
	enf.Start(a.applicationConfig.Context)
}

// checkGeneratedDir refuses a generated content directory that is, contains
// or lies inside a directory that holds something else: the models, the
// backends, the data, the uploads or the settings. It also refuses the home
// directory of the user and the file system root.
func checkGeneratedDir(cfg *config.ApplicationConfig, dir string) error {
	reserved := []collectors.Reserved{
		{Name: "data path", Path: cfg.DataPath},
		{Name: "upload directory", Path: cfg.UploadDir},
		{Name: "configuration directory", Path: cfg.DynamicConfigsDir},
	}
	if cfg.SystemState != nil {
		reserved = append(reserved,
			collectors.Reserved{Name: "models path", Path: cfg.SystemState.Model.ModelsPath},
			collectors.Reserved{Name: "backends path", Path: cfg.SystemState.Backend.BackendsPath})
	}
	return collectors.CheckNoOverlap(dir, append(reserved, collectors.ReservedHome()...)...)
}

// modelCollectorOptions wires a models collector to the running application.
// The storage reclaim and the disk space reclaimer of the prompt cache each
// build their own collector from it.
func (a *Application) modelCollectorOptions() modelcollector.Options {
	gs := a.galleryService
	ml := a.modelLoader
	return modelcollector.Options{
		SystemState: a.applicationConfig.SystemState,
		Configs:     a.backendLoader,
		Usage:       a.ModelUsage(),
		Loaded: func() []string {
			var names []string
			for _, m := range ml.ListLoadedModels() {
				names = append(names, m.ID)
			}
			// A model that is loading is not in the store yet.
			return append(names, ml.LoadingModelIDs()...)
		},
		Busy: func(name string) bool {
			return gs.HasUnfinished(func(element string) bool { return element == name })
		},
		Delete: gs.DeleteModelNow,
	}
}
