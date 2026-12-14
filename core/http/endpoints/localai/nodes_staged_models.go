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

// maxStagedQueryBytes bounds the body of a staged models query.
const maxStagedQueryBytes = 4 << 20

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
		ctx := c.Request().Context()
		id := c.Param("id")
		node, err := registry.Get(ctx, id)
		if err != nil {
			return c.JSON(http.StatusNotFound, nodeError(http.StatusNotFound, "node not found"))
		}
		// A node that no admin approved has no staged models and learns
		// nothing about this server.
		if node.Status == nodes.StatusPending || (node.NodeType != "" && node.NodeType != nodes.NodeTypeBackend) {
			return c.JSON(http.StatusForbidden, nodeError(http.StatusForbidden, "this node has no staged models"))
		}
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxStagedQueryBytes)
		var q workerctl.StagedModelsQuery
		if err := c.Bind(&q); err != nil {
			return c.JSON(http.StatusBadRequest, nodeError(http.StatusBadRequest, "invalid staged models query"))
		}
		answer, err := opts.staged.StagedModels(ctx, id, q)
		if err != nil {
			xlog.Warn("Could not answer about the staged models of a node", "id", id, "error", err)
			return c.JSON(http.StatusInternalServerError, nodeError(http.StatusInternalServerError, "could not answer about the staged models"))
		}
		return c.JSON(http.StatusOK, answer)
	}
}
