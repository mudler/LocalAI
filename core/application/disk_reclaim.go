package application

import (
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/diskreclaim"
)

// diskReclaimSources are the tiers of the disk space reclaimer that only the
// application can build: the staging leftovers and the previous builds of
// backends. The models that an administrator installed are never a tier: they
// are the only copy. Only a worker has a tier for models, its staged copies.
func (a *Application) diskReclaimSources(o *config.ApplicationConfig) []diskreclaim.Source {
	if o.SystemState == nil {
		return nil
	}
	return []diskreclaim.Source{
		&diskreclaim.StagingSource{ModelsPath: o.SystemState.Model.ModelsPath, StagingPath: o.SystemState.StagingPath},
		&diskreclaim.BackendsSource{BackendsPath: o.SystemState.Backend.BackendsPath, InUse: a.backendInUse},
	}
}

// keepsPreviousHere reports whether a library install on this host keeps the
// build it replaces. In a cluster it does not: a roll back there acts on the
// workers, and nothing could bring this build back.
func (a *Application) keepsPreviousHere() bool {
	return a.applicationConfig.KeepPreviousVersions && a.galleryService != nil && !a.galleryService.ClusterBackends()
}

// backendInUse reports that a model that is loaded or loading runs this
// backend, or that an install or upgrade of it is unfinished. The match is
// loose on purpose (a variant such as "cuda12-llama-cpp" belongs to
// "llama-cpp"): a wrong yes only keeps a previous build a little longer.
func (a *Application) backendInUse(backend string) bool {
	if a.modelLoader != nil && a.backendLoader != nil {
		ids := a.modelLoader.LoadingModelIDs()
		for _, m := range a.modelLoader.ListLoadedModels() {
			ids = append(ids, m.ID)
		}
		for _, id := range ids {
			cfg, ok := a.backendLoader.GetModelConfig(id)
			if !ok || cfg.Backend == "" {
				continue
			}
			if strings.Contains(backend, cfg.Backend) || strings.Contains(cfg.Backend, backend) {
				return true
			}
		}
	}
	if gs := a.galleryService; gs != nil {
		return gs.HasUnfinished(func(element string) bool { return element == backend })
	}
	return false
}
