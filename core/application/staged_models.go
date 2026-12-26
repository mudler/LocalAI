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
	registry := a.WorkerRegistry()
	if registry == nil || a.backendLoader == nil {
		return nil, errors.New("this instance has no workers")
	}
	answerer := nodes.StagedModelAnswerer{
		Replicas:     registry.GetNodeModels,
		Config:       a.backendLoader.GetModelConfig,
		SharedModels: a.applicationConfig.Distributed.SharedModels,
		OlderWorkers: registry.HasOlderWorkers,
		Staged:       registry.StagedFiles,
		Override: func(ctx context.Context, id string) (*workerctl.ReclaimOverride, error) {
			node, err := registry.Get(ctx, id)
			if err != nil {
				return nil, err
			}
			return nodes.ReclaimOverrideOf(node), nil
		},
	}
	// Warm failover targets are pinned without saying so in their
	// configuration. Every frontend computes the same set.
	if a.failoverManager != nil {
		answerer.Pinned = a.failoverManager.WarmTargets
	}
	if state := a.applicationConfig.SystemState; state != nil {
		answerer.ModelsPath = state.Model.ModelsPath
	}
	return answerer.Answer(ctx, nodeID, q)
}

// NodeStorage is the storage reclaim of the workers, or nil on an instance
// with no workers. It keeps no state: the overrides are on the node rows.
func (a *Application) NodeStorage() *nodes.WorkerStorage {
	registry := a.WorkerRegistry()
	if registry == nil {
		return nil
	}
	control, _ := a.WorkerControl().(nodes.ReclaimControl)
	cache, _ := a.WorkerControl().(nodes.PromptCacheControl)
	return &nodes.WorkerStorage{
		Registry: registry, Control: control, PromptCache: cache,
		ClusterPromptCache: func() nodes.ClusterPromptCache {
			c := a.ApplicationConfig().PromptCache
			return nodes.ClusterPromptCache{LowFreeMiB: c.LowFreeMiB, ReclaimOn: !c.ReclaimDisabled, ReclaimDryRun: c.ReclaimDryRun}
		},
		OnPromptCacheChange: a.kickPromptCache,
	}
}
