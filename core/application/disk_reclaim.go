package application

import (
	"context"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/diskreclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/modelcollector"
)

// diskReclaimSources are the tiers of the disk space reclaimer that only the
// application can build: the staging leftovers, the previous builds of
// backends and, when the administrator allows it, idle models.
//
// In distributed mode a frontend never deletes models to make room: deleting
// a model there also removes it from the workers.
func (a *Application) diskReclaimSources(o *config.ApplicationConfig) []diskreclaim.Source {
	if o.SystemState == nil {
		return nil
	}
	src := []diskreclaim.Source{
		&diskreclaim.StagingSource{ModelsPath: o.SystemState.Model.ModelsPath, StagingPath: o.SystemState.StagingPath},
		&diskreclaim.BackendsSource{BackendsPath: o.SystemState.Backend.BackendsPath, InUse: a.backendInUse},
	}
	if a.distributed == nil {
		src = append(src, &lazyModelsSource{a: a})
	}
	return src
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

// lazyModelsSource builds the models collector when it is first needed: the
// gallery service starts after the prompt cache does.
type lazyModelsSource struct {
	a    *Application
	once sync.Once
	src  *diskreclaim.ModelsSource
}

func (l *lazyModelsSource) Tier() diskreclaim.Tier { return diskreclaim.TierModels }

func (l *lazyModelsSource) source() *diskreclaim.ModelsSource {
	if l.a.galleryService == nil || l.a.backendLoader == nil || l.a.modelLoader == nil {
		return nil
	}
	l.once.Do(func() {
		l.src = &diskreclaim.ModelsSource{Collector: modelcollector.New(l.a.modelCollectorOptions())}
	})
	return l.src
}

func (l *lazyModelsSource) Candidates(ctx context.Context) ([]diskreclaim.Candidate, error) {
	if s := l.source(); s != nil {
		return s.Candidates(ctx)
	}
	return nil, nil
}

func (l *lazyModelsSource) Delete(ctx context.Context, c diskreclaim.Candidate) error {
	if s := l.source(); s != nil {
		return s.Delete(ctx, c)
	}
	return diskreclaim.ErrSkipped
}
