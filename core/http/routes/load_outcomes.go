package routes

import (
	"context"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/model"
)

// loadOutcomeScope reads which models and workers exist now.
func loadOutcomeScope(cl *config.ModelConfigLoader, ml *model.ModelLoader, app *application.Application) localai.LoadOutcomeScope {
	scope := localai.LoadOutcomeScope{
		// A model can also be a bare file with no configuration.
		ModelExists: func(name string) bool {
			_, ok := cl.GetModelConfig(name)
			return ok || ml.ExistsInModelPath(name)
		},
	}
	if registry := app.WorkerRegistry(); registry != nil {
		scope.WorkerIDs = func(ctx context.Context) ([]string, error) {
			workers, err := registry.List(ctx)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(workers))
			for _, w := range workers {
				ids = append(ids, w.ID)
			}
			return ids, nil
		}
	}
	return scope
}
