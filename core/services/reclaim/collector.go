package reclaim

import (
	"context"
	"time"
)

// Collector is what the enforcer needs from one storage category. A collector
// knows how to list the items of the category, how much disk it uses, which
// filesystem backs it, and how to delete one item. It decides which items are
// protected (for example a loaded model); the planner never deletes those.
//
// LastUsed must never be zero. A collector that has no usage record falls
// back to the creation or modification time of the item.
type Collector interface {
	// Category names the storage category this collector serves.
	Category() Category
	// Items lists every item in the category now, protected ones included.
	Items(ctx context.Context) ([]Item, error)
	// DiskPath is a path on the filesystem that backs the category. The
	// enforcer reads free and total space from it.
	DiskPath() string
	// Delete removes one item and everything that belongs to it. It must be
	// safe to call for an item that is already gone.
	Delete(ctx context.Context, item Item) error
}

// Event reports one deletion. The enforcer logs it and hands it to the sink so
// the UI and the API can show recent reclaim activity.
type Event struct {
	Category Category
	Item     Item
	Reason   Reason
	// DryRun is true when the plan was only computed, nothing was deleted.
	DryRun bool
	// Time is when the enforcer recorded the event. The enforcer sets it.
	Time time.Time
}
