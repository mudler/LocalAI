package localai

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/changeorigin"
	"github.com/mudler/LocalAI/core/services/reclaim"
)

// The response types are in the reclaim package, so that the assistant tools
// return the same JSON.

// StorageReclaimRequest is the body of POST /api/storage/reclaim.
type StorageReclaimRequest struct {
	// Category is models, outputs or staging.
	Category string `json:"category"`
	// DryRun computes the plan and deletes nothing. It is true when left out:
	// a request has to say dry_run false to delete.
	DryRun *bool `json:"dry_run,omitempty"`
	// IncomingBytes is the size of a write that has not happened yet, such as
	// a model download. The plan makes room for it. Dry runs only.
	IncomingBytes int64 `json:"incoming_bytes,omitempty"`
	// IncludeItems adds to the answer the state of every item, in the order of
	// deletion. Dry runs of the models only: their number is bounded by the
	// installed models.
	IncludeItems bool `json:"include_items,omitempty"`
}

// StorageLimitError is the body of the answer with status 507.
type StorageLimitError struct {
	Error StorageLimitDetail `json:"error"`
}

// StorageLimitDetail is the error object of a storage limit that cannot be met.
type StorageLimitDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	// Category is the storage category that cannot get under its limit.
	Category string `json:"category"`
	// Needed is the size of the write that triggered the check, in bytes.
	Needed int64 `json:"needed"`
	// Limit is the limit that cannot be met, in bytes.
	Limit int64 `json:"limit"`
	// LimitKind is max_size, min_free or disk_total.
	LimitKind string `json:"limit_kind"`
	// ShortfallBytes is what would still be missing after deleting
	// everything that is not protected.
	ShortfallBytes int64 `json:"shortfall_bytes"`
	// KeptBytes is what the category still uses when everything that may be
	// deleted is gone. LargerThanLimit is true when the write alone is above
	// the limit.
	KeptBytes       int64 `json:"kept_bytes"`
	LargerThanLimit bool  `json:"larger_than_limit,omitempty"`
}

// StorageBlocked is the body of a 409 for a worker that may not delete now.
type StorageBlocked struct {
	Error StorageBlockedDetail `json:"error"`
}

// StorageBlockedDetail is the error object of StorageBlocked.
type StorageBlockedDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	// Reason is shared_directory, older_workers, unverified,
	// frontend_unreachable or overlapping_directories.
	Reason string `json:"reason"`
}

func storageError(c echo.Context, status int, typ, msg string) error {
	return c.JSON(status, map[string]any{"error": map[string]any{"type": typ, "message": msg}})
}

// StorageStatusEndpoint returns the storage reclaim state of every category.
// @Summary Get the storage reclaim state
// @Description Returns, for each storage category (models, outputs, staging), whether reclaim is enabled, the bytes used, the limits, the free and total space of the disk and the number of items, together with the last deletions the reclaim made. Administrators only.
// @Tags storage
// @Produce json
// @Success 200 {object} reclaim.StatusView
// @Router /api/storage [get]
func StorageStatusEndpoint(r reclaim.Reclaimer) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSON(http.StatusOK, reclaim.BuildStatus(c.Request().Context(), r))
	}
}

// StorageReclaimEndpoint computes, and when asked executes, a reclaim plan.
// @Summary Plan or run a storage reclaim
// @Description Computes which items of a storage category the reclaim would delete, least recently used first, and skips the items that are in use. With dry_run true, or left out, nothing is deleted; a dry run also takes incoming_bytes, to plan for a download that has not happened, and for the models include_items, to list every model with its place in the order of deletion. With dry_run false the plan is carried out, but only when the category is enabled and the plan meets every limit; otherwise nothing is deleted and the answer is 409 or 507. Administrators only.
// @Tags storage
// @Accept json
// @Produce json
// @Param request body StorageReclaimRequest true "Category and dry run flag"
// @Success 200 {object} reclaim.PlanView
// @Failure 400 {object} schema.ErrorResponse
// @Failure 404 {object} schema.ErrorResponse
// @Failure 409 {object} schema.ErrorResponse
// @Failure 507 {object} StorageLimitError
// @Router /api/storage/reclaim [post]
func StorageReclaimEndpoint(r reclaim.Reclaimer) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req StorageReclaimRequest
		if err := c.Bind(&req); err != nil {
			return storageError(c, http.StatusBadRequest, "invalid_request", "the body is not valid JSON")
		}
		cat, err := reclaim.ParseCategory(req.Category)
		if err != nil {
			return storageError(c, http.StatusBadRequest, "invalid_request", err.Error())
		}
		dryRun := req.DryRun == nil || *req.DryRun
		switch {
		case req.IncomingBytes < 0 || req.IncomingBytes > reclaim.MaxIncoming:
			return storageError(c, http.StatusBadRequest, "invalid_request", "incoming_bytes is out of range")
		case !dryRun && (req.IncomingBytes > 0 || req.IncludeItems):
			// A real run for a write that may never happen would delete for nothing.
			return storageError(c, http.StatusBadRequest, "invalid_request", "incoming_bytes and include_items are for dry runs")
		case req.IncludeItems && cat != reclaim.CategoryModels:
			return storageError(c, http.StatusBadRequest, "invalid_request", "include_items is for the models category")
		}
		var view reclaim.PlanView
		if dryRun {
			view, err = reclaim.Preview(c.Request().Context(), r, cat, reclaim.PreviewOptions{Incoming: req.IncomingBytes, Items: req.IncludeItems})
		} else {
			view, err = reclaim.Run(changeorigin.Context(c), r, cat, false)
		}
		var limitErr *reclaim.StorageLimitError
		switch {
		case errors.As(err, &limitErr):
			return c.JSON(http.StatusInsufficientStorage, StorageLimitError{Error: StorageLimitDetail{
				Type: "storage_limit", Message: limitErr.Error(), Category: string(limitErr.Category),
				Needed: limitErr.Needed, Limit: limitErr.Limit, LimitKind: limitErr.LimitKind, ShortfallBytes: limitErr.Shortfall,
				KeptBytes: limitErr.Kept, LargerThanLimit: limitErr.TooLarge,
			}})
		case errors.Is(err, reclaim.ErrCategoryDisabled):
			return storageError(c, http.StatusConflict, "storage_reclaim_disabled",
				"storage reclaim is not enabled for "+string(cat)+"; nothing was deleted")
		case errors.Is(err, reclaim.ErrNoCollector):
			return storageError(c, http.StatusNotFound, "not_found", err.Error())
		case err != nil:
			return storageError(c, http.StatusInternalServerError, "server_error", err.Error())
		}
		return c.JSON(http.StatusOK, view)
	}
}
