// SPDX-License-Identifier: MIT
package localai

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// StagedModels answers a backend node about the models staged to it.
type StagedModels interface {
	StagedModels(ctx context.Context, nodeID string, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error)
}

// WithStagedModels serves POST /api/node/{id}/staged-models.
func WithStagedModels(s StagedModels) RegisterOption {
	return func(o *registerOptions) { o.staged = s }
}

// NodeStagedModelsEndpoint answers the storage reclaim of a worker: which of
// its staged models are pinned or in use, which files the frontend can send
// again, and whether the worker shares the models directory. A worker deletes
// nothing without this answer.
func NodeStagedModelsEndpoint(registry *nodes.NodeRegistry, options ...RegisterOption) echo.HandlerFunc {
	opts := newRegisterOptions(options)
	return func(c echo.Context) error {
		if opts.staged == nil {
			return c.JSON(http.StatusConflict, nodeError(http.StatusConflict, "this frontend cannot answer about staged models"))
		}
		var q workerctl.StagedModelsQuery
		if err := c.Bind(&q); err != nil {
			return c.JSON(http.StatusBadRequest, nodeError(http.StatusBadRequest, "invalid staged models query"))
		}
		ctx := c.Request().Context()
		id := c.Param("id")
		if _, err := registry.Get(ctx, id); err != nil {
			return c.JSON(http.StatusNotFound, nodeError(http.StatusNotFound, "node not found"))
		}
		answer, err := opts.staged.StagedModels(ctx, id, q)
		if err != nil {
			xlog.Warn("Could not answer about the staged models of a node", "id", id, "error", err)
			return c.JSON(http.StatusInternalServerError, nodeError(http.StatusInternalServerError, "could not answer about the staged models"))
		}
		return c.JSON(http.StatusOK, answer)
	}
}
