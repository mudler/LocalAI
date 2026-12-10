// SPDX-License-Identifier: MIT
package localai

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// NodeStorage is the storage reclaim of the workers. *nodes.WorkerStorage is
// one.
type NodeStorage interface {
	Status(ctx context.Context, nodeID string) (*nodes.NodeStorageView, error)
	SetSettings(ctx context.Context, nodeID string, models, staging *workerctl.ReclaimLimits) (*nodes.NodeStorageView, error)
	ClearSettings(ctx context.Context, nodeID, category string) (*nodes.NodeStorageView, error)
	Run(ctx context.Context, nodeID, category string, dryRun bool) (*nodes.NodeStorageRunView, error)
}

// WithNodeStorage serves /api/nodes/{id}/reclaim.
func WithNodeStorage(s NodeStorage) RegisterOption {
	return func(o *registerOptions) { o.storage = s }
}

// NodeStorageSettingsRequest sets the storage reclaim override of a node. Each
// category given replaces the override of that category. Inside a category, an
// absent field is not overridden. An empty max_size is no cap, an empty
// min_free or ttl is the default of the category, and "0" switches a floor or
// a time to live off.
type NodeStorageSettingsRequest struct {
	Models  *workerctl.ReclaimLimits `json:"models,omitempty"`
	Staging *workerctl.ReclaimLimits `json:"staging,omitempty"`
}

// NodeStorageRunRequest asks for the plan of one category of a node.
type NodeStorageRunRequest struct {
	// Category is models or staging.
	Category string `json:"category"`
	// DryRun defaults to true: nothing is deleted unless it is false.
	DryRun *bool `json:"dry_run,omitempty"`
}

func nodeStorage(options []RegisterOption, serve func(c echo.Context, s NodeStorage) error) echo.HandlerFunc {
	opts := newRegisterOptions(options)
	return func(c echo.Context) error {
		if opts.storage == nil {
			return c.JSON(http.StatusConflict, nodeError(http.StatusConflict, "worker storage needs distributed mode"))
		}
		return serve(c, opts.storage)
	}
}

func nodeStorageFailure(c echo.Context, category string, err error) error {
	var limitErr *reclaim.StorageLimitError
	switch {
	case errors.As(err, &limitErr):
		return c.JSON(http.StatusInsufficientStorage, StorageLimitError{Error: StorageLimitDetail{
			Type: "storage_limit", Message: limitErr.Error(), Category: string(limitErr.Category),
			Needed: limitErr.Needed, Limit: limitErr.Limit, LimitKind: limitErr.LimitKind, ShortfallBytes: limitErr.Shortfall,
		}})
	case errors.Is(err, reclaim.ErrCategoryDisabled):
		return storageError(c, http.StatusConflict, "storage_reclaim_disabled",
			"storage reclaim is not enabled for "+category+" on this node; nothing was deleted")
	case errors.Is(err, nodes.ErrInvalidStorageRequest):
		return c.JSON(http.StatusBadRequest, nodeError(http.StatusBadRequest, err.Error()))
	case errors.Is(err, nodes.ErrNodeNotFound):
		return c.JSON(http.StatusNotFound, nodeError(http.StatusNotFound, "node not found"))
	}
	xlog.Error("Could not serve the storage of a node", "id", c.Param("id"), "error", err)
	return c.JSON(http.StatusInternalServerError, nodeError(http.StatusInternalServerError, "could not serve the storage of the node"))
}

// GetNodeStorageEndpoint returns the storage reclaim of a node.
//
// @Summary Storage reclaim of a node
// @Description Effective settings and their source, availability, disk usage, staged models and recent deletions of one worker. An older or unreachable worker answers 200 with supported or reachable false.
// @Tags storage
// @Produce json
// @Param id path string true "Node ID"
// @Success 200 {object} nodes.NodeStorageView
// @Failure 404 {object} map[string]any
// @Router /api/nodes/{id}/reclaim [get]
func GetNodeStorageEndpoint(options ...RegisterOption) echo.HandlerFunc {
	return nodeStorage(options, func(c echo.Context, s NodeStorage) error {
		view, err := s.Status(c.Request().Context(), c.Param("id"))
		if err != nil {
			return nodeStorageFailure(c, "", err)
		}
		return c.JSON(http.StatusOK, view)
	})
}

// SetNodeStorageSettingsEndpoint sets the storage reclaim override of a node.
//
// @Summary Set the storage reclaim override of a node
// @Description Overrides the flags of one worker without a restart. The override is stored in the cluster and survives restarts.
// @Tags storage
// @Accept json
// @Produce json
// @Param id path string true "Node ID"
// @Param request body NodeStorageSettingsRequest true "Settings per category"
// @Success 200 {object} nodes.NodeStorageView
// @Failure 400 {object} map[string]any
// @Failure 404 {object} map[string]any
// @Router /api/nodes/{id}/reclaim/settings [put]
func SetNodeStorageSettingsEndpoint(options ...RegisterOption) echo.HandlerFunc {
	return nodeStorage(options, func(c echo.Context, s NodeStorage) error {
		var req NodeStorageSettingsRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, nodeError(http.StatusBadRequest, "the body is not valid JSON"))
		}
		view, err := s.SetSettings(c.Request().Context(), c.Param("id"), req.Models, req.Staging)
		if err != nil {
			return nodeStorageFailure(c, "", err)
		}
		return c.JSON(http.StatusOK, view)
	})
}

// ClearNodeStorageSettingsEndpoint returns a node to its flags.
//
// @Summary Clear the storage reclaim override of a node
// @Tags storage
// @Produce json
// @Param id path string true "Node ID"
// @Param category query string false "models or staging; empty clears both"
// @Success 200 {object} nodes.NodeStorageView
// @Failure 400 {object} map[string]any
// @Failure 404 {object} map[string]any
// @Router /api/nodes/{id}/reclaim/settings [delete]
func ClearNodeStorageSettingsEndpoint(options ...RegisterOption) echo.HandlerFunc {
	return nodeStorage(options, func(c echo.Context, s NodeStorage) error {
		view, err := s.ClearSettings(c.Request().Context(), c.Param("id"), c.QueryParam("category"))
		if err != nil {
			return nodeStorageFailure(c, "", err)
		}
		return c.JSON(http.StatusOK, view)
	})
}

// RunNodeStorageEndpoint plans or runs the storage reclaim of a node.
//
// @Summary Preview or run the storage reclaim of a node
// @Description dry_run defaults to true. A real run deletes the least recently used items of one category of one worker.
// @Tags storage
// @Accept json
// @Produce json
// @Param id path string true "Node ID"
// @Param request body NodeStorageRunRequest true "Category and dry_run"
// @Success 200 {object} nodes.NodeStorageRunView
// @Failure 400 {object} map[string]any
// @Failure 404 {object} map[string]any
// @Failure 409 {object} map[string]any
// @Failure 507 {object} StorageLimitError
// @Router /api/nodes/{id}/reclaim/run [post]
func RunNodeStorageEndpoint(options ...RegisterOption) echo.HandlerFunc {
	return nodeStorage(options, func(c echo.Context, s NodeStorage) error {
		var req NodeStorageRunRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, nodeError(http.StatusBadRequest, "the body is not valid JSON"))
		}
		view, err := s.Run(c.Request().Context(), c.Param("id"), req.Category, req.DryRun == nil || *req.DryRun)
		if err != nil {
			return nodeStorageFailure(c, req.Category, err)
		}
		return c.JSON(http.StatusOK, view)
	})
}
