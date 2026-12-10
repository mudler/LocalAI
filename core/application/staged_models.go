// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// StagedModels answers a worker that asks about the models staged to it. It
// reads only what every frontend sees alike (the replicas in the database,
// the model configurations and files), so any frontend may answer.
func (a *Application) StagedModels(ctx context.Context, nodeID string, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	if a.distributed == nil || a.backendLoader == nil {
		return nil, errors.New("distributed mode is not enabled")
	}
	answerer := nodes.StagedModelAnswerer{
		Replicas:     a.distributed.Registry.GetNodeModels,
		Config:       a.backendLoader.GetModelConfig,
		SharedModels: a.applicationConfig.Distributed.SharedModels,
	}
	if state := a.applicationConfig.SystemState; state != nil {
		answerer.ModelsPath = state.Model.ModelsPath
	}
	return answerer.Answer(ctx, nodeID, q)
}
