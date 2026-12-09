package localai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

// StorageReclaimer is what the storage endpoints need from the enforcer.
// *reclaim.Enforcer is one.
type StorageReclaimer interface {
	Registered() []reclaim.Category
	Plan(ctx context.Context, cat reclaim.Category, incoming int64) (reclaim.Report, error)
	Reclaim(ctx context.Context, cat reclaim.Category, incoming int64) (reclaim.Result, error)
	Recent() []reclaim.Event
}

// StorageLimits are the limits of a category, with the defaults applied. A
// value of 0 means the limit is off.
type StorageLimits struct {
	// MaxSizeBytes is the most the category may use.
	MaxSizeBytes int64 `json:"max_size_bytes"`
	// MinFreeBytes is the free space to keep, as an amount.
	MinFreeBytes int64 `json:"min_free_bytes"`
	// MinFreePercent is the free space to keep, as a share of the disk.
	MinFreePercent float64 `json:"min_free_percent"`
	// TTLSeconds is how long an item may stay unused.
	TTLSeconds int64 `json:"ttl_seconds"`
}

// StorageCategory is the state of one storage category.
type StorageCategory struct {
	Category string `json:"category"`
	// Available is false when this server has no collector for the category.
	Available bool `json:"available"`
	// Enabled is whether the category is switched on. Nothing is deleted from
	// a category that is not enabled.
	Enabled        bool          `json:"enabled"`
	UsedBytes      int64         `json:"used_bytes"`
	ItemCount      int           `json:"item_count"`
	ProtectedCount int           `json:"protected_count"`
	Limits         StorageLimits `json:"limits"`
	// DiskFreeBytes and DiskTotalBytes describe the disk that holds the
	// category. They are 0 when the disk could not be read.
	DiskFreeBytes  int64 `json:"disk_free_bytes"`
	DiskTotalBytes int64 `json:"disk_total_bytes"`
	// Error says why the state could not be read, for example a bad setting.
	Error string `json:"error,omitempty"`
}

// StorageEvent is one deletion made by the storage reclaim.
type StorageEvent struct {
	Time      time.Time `json:"time"`
	Category  string    `json:"category"`
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	LastUsed  time.Time `json:"last_used"`
	// Reason is ttl, size_cap or free_space.
	Reason string `json:"reason"`
}

// StorageStatus is the response of GET /api/storage.
type StorageStatus struct {
	// Categories lists every category, in a fixed order.
	Categories []StorageCategory `json:"categories"`
	// RecentEvents lists the last deletions, the newest first.
	RecentEvents []StorageEvent `json:"recent_events"`
}

// StorageReclaimRequest is the body of POST /api/storage/reclaim.
type StorageReclaimRequest struct {
	// Category is models, outputs or staging.
	Category string `json:"category"`
	// DryRun computes the plan and deletes nothing. It is true when left out:
	// a request has to say dry_run false to delete.
	DryRun *bool `json:"dry_run,omitempty"`
}

// StorageItem is one item of a plan.
type StorageItem struct {
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	LastUsed  time.Time `json:"last_used"`
	// Reason is ttl, size_cap or free_space. It is empty for a protected item.
	Reason string `json:"reason,omitempty"`
}

// StorageReclaimResponse is the plan, and what was deleted when dry_run is
// false.
type StorageReclaimResponse struct {
	Category string `json:"category"`
	Enabled  bool   `json:"enabled"`
	DryRun   bool   `json:"dry_run"`
	// Sufficient is true when deleting the whole plan meets every limit.
	Sufficient bool `json:"sufficient"`
	// BytesFreed is what the plan frees, or what the run freed.
	BytesFreed int64 `json:"bytes_freed"`
	// ShortfallBytes is how much is still missing when the plan is not
	// sufficient.
	ShortfallBytes int64 `json:"shortfall_bytes"`
	// Evict lists the items to delete, in order.
	Evict []StorageItem `json:"evict"`
	// Protected lists the items that are in use and were skipped.
	Protected []StorageItem `json:"protected"`
	// Deleted lists the items that a real run deleted.
	Deleted []StorageItem `json:"deleted"`
	// Failed lists the errors of the deletes that failed.
	Failed []string `json:"failed,omitempty"`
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
	// LimitKind is max_size or min_free.
	LimitKind string `json:"limit_kind"`
	// ShortfallBytes is what would still be missing after deleting
	// everything that is not protected.
	ShortfallBytes int64 `json:"shortfall_bytes"`
}

func storageError(c echo.Context, status int, typ, msg string) error {
	return c.JSON(status, map[string]any{"error": map[string]any{"type": typ, "message": msg}})
}

func storageLimits(l reclaim.Limits) StorageLimits {
	return StorageLimits{
		MaxSizeBytes: l.MaxSize, MinFreeBytes: l.MinFree.Bytes, MinFreePercent: l.MinFree.Percent,
		TTLSeconds: int64(l.TTL / time.Second),
	}
}

func storageItem(it reclaim.Item, reason reclaim.Reason) StorageItem {
	return StorageItem{ID: it.ID, SizeBytes: it.Size, LastUsed: it.LastUsed, Reason: string(reason)}
}

// StorageStatusEndpoint returns the storage reclaim state of every category.
// @Summary Get the storage reclaim state
// @Description Returns, for each storage category (models, outputs, staging), whether reclaim is enabled, the bytes used, the limits, the free and total space of the disk and the number of items, together with the last deletions the reclaim made. Administrators only.
// @Tags storage
// @Produce json
// @Success 200 {object} StorageStatus
// @Router /api/storage [get]
func StorageStatusEndpoint(r StorageReclaimer) echo.HandlerFunc {
	return func(c echo.Context) error {
		registered := map[reclaim.Category]bool{}
		for _, cat := range r.Registered() {
			registered[cat] = true
		}
		out := StorageStatus{Categories: []StorageCategory{}, RecentEvents: []StorageEvent{}}
		for _, cat := range reclaim.Categories {
			sc := StorageCategory{Category: string(cat), Available: registered[cat]}
			if sc.Available {
				rep, err := r.Plan(c.Request().Context(), cat, 0)
				if err != nil {
					sc.Error = err.Error()
				} else {
					sc.Enabled = rep.Enabled
					sc.UsedBytes = rep.Used
					sc.ItemCount = rep.ItemCount
					sc.ProtectedCount = len(rep.Protected)
					sc.Limits = storageLimits(rep.Limits)
					sc.DiskFreeBytes, sc.DiskTotalBytes = rep.DiskFree, rep.DiskTotal
				}
			}
			out.Categories = append(out.Categories, sc)
		}
		for _, ev := range r.Recent() {
			out.RecentEvents = append(out.RecentEvents, StorageEvent{
				Time: ev.Time, Category: string(ev.Category), ID: ev.Item.ID, SizeBytes: ev.Item.Size,
				LastUsed: ev.Item.LastUsed, Reason: string(ev.Reason),
			})
		}
		return c.JSON(http.StatusOK, out)
	}
}

// StorageReclaimEndpoint computes, and when asked executes, a reclaim plan.
// @Summary Plan or run a storage reclaim
// @Description Computes which items of a storage category the reclaim would delete, least recently used first, and skips the items that are in use. With dry_run true, or left out, nothing is deleted. With dry_run false the plan is carried out, but only when the category is enabled and the plan meets every limit; otherwise nothing is deleted and the answer is 409 or 507. Administrators only.
// @Tags storage
// @Accept json
// @Produce json
// @Param request body StorageReclaimRequest true "Category and dry run flag"
// @Success 200 {object} StorageReclaimResponse
// @Failure 400 {object} schema.ErrorResponse
// @Failure 404 {object} schema.ErrorResponse
// @Failure 409 {object} schema.ErrorResponse
// @Failure 507 {object} StorageLimitError
// @Router /api/storage/reclaim [post]
func StorageReclaimEndpoint(r StorageReclaimer) echo.HandlerFunc {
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
		ctx := c.Request().Context()

		var rep reclaim.Report
		resp := StorageReclaimResponse{Category: string(cat), DryRun: dryRun, Evict: []StorageItem{}, Protected: []StorageItem{}, Deleted: []StorageItem{}}
		if dryRun {
			rep, err = r.Plan(ctx, cat, 0)
		} else {
			var res reclaim.Result
			res, err = r.Reclaim(ctx, cat, 0)
			rep = res.Report
			for _, d := range res.Deleted {
				resp.Deleted = append(resp.Deleted, storageItem(d.Item, d.Reason))
			}
			for _, f := range res.Failed {
				resp.Failed = append(resp.Failed, f.Error())
			}
			resp.BytesFreed = res.BytesFreed
			if err == nil && !rep.Enabled {
				return storageError(c, http.StatusConflict, "storage_reclaim_disabled",
					"storage reclaim is not enabled for "+string(cat)+"; nothing was deleted")
			}
		}
		var limitErr *reclaim.StorageLimitError
		switch {
		case errors.As(err, &limitErr):
			return c.JSON(http.StatusInsufficientStorage, StorageLimitError{Error: StorageLimitDetail{
				Type: "storage_limit", Message: limitErr.Error(), Category: string(limitErr.Category),
				Needed: limitErr.Needed, Limit: limitErr.Limit, LimitKind: limitErr.LimitKind, ShortfallBytes: limitErr.Shortfall,
			}})
		case errors.Is(err, reclaim.ErrNoCollector):
			return storageError(c, http.StatusNotFound, "not_found", err.Error())
		case err != nil && len(resp.Failed) == 0:
			return storageError(c, http.StatusInternalServerError, "server_error", err.Error())
		}

		resp.Enabled = rep.Enabled
		resp.Sufficient = rep.Plan.Sufficient
		resp.ShortfallBytes = rep.Plan.Shortfall
		if dryRun {
			resp.BytesFreed = rep.Plan.BytesFreed
		}
		for _, e := range rep.Plan.Evict {
			resp.Evict = append(resp.Evict, storageItem(e.Item, e.Reason))
		}
		for _, p := range rep.Protected {
			resp.Protected = append(resp.Protected, storageItem(p, ""))
		}
		return c.JSON(http.StatusOK, resp)
	}
}
