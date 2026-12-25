package reclaim

import (
	"context"
	"errors"
	"time"
)

// This file holds the JSON view of the enforcer. The REST API and the
// assistant tools both return it, so they cannot drift apart.

// Reclaimer is what the views need from the enforcer. *Enforcer is one.
type Reclaimer interface {
	Registered() []Category
	Plan(ctx context.Context, cat Category, incoming int64) (Report, error)
	Reclaim(ctx context.Context, cat Category, incoming int64) (Result, error)
	Recent() []Event
}

// ErrCategoryDisabled is returned when a real run is asked for a category
// that is not enabled. Nothing is deleted.
var ErrCategoryDisabled = errors.New("storage reclaim is not enabled for this category")

// LimitsView are the limits of a category, with the defaults applied. A
// value of 0 means the limit is off.
type LimitsView struct {
	// MaxSizeBytes is the most the category may use.
	MaxSizeBytes int64 `json:"max_size_bytes"`
	// MinFreeBytes is the free space to keep, as an amount.
	MinFreeBytes int64 `json:"min_free_bytes"`
	// MinFreePercent is the free space to keep, as a share of the disk.
	MinFreePercent float64 `json:"min_free_percent"`
	// MinFreeAuto is true when the floor follows the low watermark of the
	// disk prompt cache. MinFreeBytes then holds the watermark of this disk.
	MinFreeAuto bool `json:"min_free_auto,omitempty"`
	// TTLSeconds is how long an item may stay unused.
	TTLSeconds int64 `json:"ttl_seconds"`
}

// CategoryView is the state of one storage category.
type CategoryView struct {
	Category string `json:"category"`
	// Available is false when this server has no collector for the category.
	Available bool `json:"available"`
	// Enabled is whether the category is switched on. Nothing is deleted from
	// a category that is not enabled.
	Enabled        bool       `json:"enabled"`
	UsedBytes      int64      `json:"used_bytes"`
	ItemCount      int        `json:"item_count"`
	ProtectedCount int        `json:"protected_count"`
	Limits         LimitsView `json:"limits"`
	// DiskFreeBytes and DiskTotalBytes describe the disk that holds the
	// category. They are 0 when the disk could not be read.
	DiskFreeBytes  int64 `json:"disk_free_bytes"`
	DiskTotalBytes int64 `json:"disk_total_bytes"`
	// Error says why the state could not be read, for example a bad setting.
	Error string `json:"error,omitempty"`
}

// MaxListedItems is how many items of each list a PlanView carries. The
// totals say how many there are.
const MaxListedItems = 200

// itemName is the identifier that leaves the server for an item.
func itemName(it Item) string {
	if it.Name != "" {
		return it.Name
	}
	return it.ID
}

// EventView is one deletion made by the storage reclaim.
type EventView struct {
	Time     time.Time `json:"time"`
	Category string    `json:"category"`
	// ID is the model name, or the path of the file below the directory of
	// its category.
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	LastUsed  time.Time `json:"last_used"`
	// Reason is ttl, size_cap or free_space.
	Reason string `json:"reason"`
}

// StatusView is the storage reclaim state of the whole server.
type StatusView struct {
	// Categories lists every category, in a fixed order.
	Categories []CategoryView `json:"categories"`
	// RecentEvents lists the last deletions, the newest first.
	RecentEvents []EventView `json:"recent_events"`
}

// ItemView is one item of a plan.
type ItemView struct {
	// ID is the model name, or the path of the file below the directory of
	// its category.
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	LastUsed  time.Time `json:"last_used"`
	// Reason is ttl, size_cap or free_space. It is empty for a protected item.
	Reason string `json:"reason,omitempty"`
	// ProtectedReason says why a protected item is kept: in_use, pinned,
	// replica, recent, transferring, unknown or blocked. It is empty for an
	// item that is not protected, and when the reason is not known, such as
	// in the answer of a worker of an older version.
	ProtectedReason string `json:"protected_reason,omitempty"`
}

// PlanView is a plan, and what was deleted when the run was not a dry run.
type PlanView struct {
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
	// Evict lists the items to delete, in order. It stops at MaxListedItems.
	Evict []ItemView `json:"evict"`
	// EvictTotal is how many items the plan deletes, listed or not.
	EvictTotal int `json:"evict_total"`
	// Protected lists the items that are in use and were skipped. It stops
	// at MaxListedItems.
	Protected []ItemView `json:"protected"`
	// ProtectedTotal is how many items are in use, listed or not.
	ProtectedTotal int `json:"protected_total"`
	// Deleted lists the items that a real run deleted. It stops at
	// MaxListedItems.
	Deleted []ItemView `json:"deleted"`
	// DeletedTotal is how many items a real run deleted, listed or not.
	DeletedTotal int `json:"deleted_total"`
	// Skipped lists the items of the plan that came into use before the
	// delete and were left alone. They are not counted as freed.
	Skipped []ItemView `json:"skipped"`
	// Failed lists the errors of the deletes that failed.
	Failed []string `json:"failed,omitempty"`
	// IncomingBytes is the size of the write the dry run made room for.
	IncomingBytes int64 `json:"incoming_bytes,omitempty"`
	// LimitKind names the limit that is not met when the plan is not
	// sufficient: max_size, min_free or disk_total. LimitBytes is that limit.
	LimitKind  string `json:"limit_kind,omitempty"`
	LimitBytes int64  `json:"limit_bytes,omitempty"`
	// KeptBytes is what the category still uses when everything that may be
	// deleted is gone. LargerThanLimit is true when the incoming write alone
	// is above the limit.
	KeptBytes       int64 `json:"kept_bytes,omitempty"`
	LargerThanLimit bool  `json:"larger_than_limit,omitempty"`
	// Items lists every item of the category, in the order of deletion. It is
	// present only when the request asked for it.
	Items []ItemStatusView `json:"items,omitempty"`
}

// ItemStatusView is what the reclaim would do with one item.
type ItemStatusView struct {
	ID        string    `json:"id"`
	SizeBytes int64     `json:"size_bytes"`
	LastUsed  time.Time `json:"last_used"`
	// Protected items are in use or pinned and are never deleted.
	Protected bool `json:"protected,omitempty"`
	// Position is the place of the item in the order of deletion, from 1. It
	// is 0 for an item that is never deleted: a protected one, one that frees
	// no space, or any item of a category that is off or has no limit.
	Position int `json:"position,omitempty"`
	// DueReason is set when the next background check deletes the item: ttl,
	// size_cap or free_space.
	DueReason string `json:"due_reason,omitempty"`
}

// LimitFailure describes a limit that cannot be met, with the fields of the
// storage_limit error of the API.
type LimitFailure struct {
	Category       string `json:"category"`
	Needed         int64  `json:"needed"`
	Limit          int64  `json:"limit"`
	LimitKind      string `json:"limit_kind"`
	ShortfallBytes int64  `json:"shortfall_bytes"`
	// KeptBytes and LargerThanLimit say why, as in PlanView.
	KeptBytes       int64 `json:"kept_bytes"`
	LargerThanLimit bool  `json:"larger_than_limit,omitempty"`
}

// LimitFailureOf returns the facts of the *StorageLimitError in err, or nil.
func LimitFailureOf(err error) *LimitFailure {
	var e *StorageLimitError
	if !errors.As(err, &e) {
		return nil
	}
	return &LimitFailure{
		Category: string(e.Category), Needed: e.Needed, Limit: e.Limit,
		LimitKind: e.LimitKind, ShortfallBytes: e.Shortfall,
		KeptBytes: e.Kept, LargerThanLimit: e.TooLarge,
	}
}

func itemStatuses(rep Report) []ItemStatusView {
	due := map[string]Reason{}
	if rep.Enabled {
		for _, ev := range timerEvictions(rep.Plan) {
			due[ev.Item.ID] = ev.Reason
		}
	}
	out := make([]ItemStatusView, 0, len(rep.Items))
	position := 0
	for _, it := range policyOrder(rep.Items) {
		v := ItemStatusView{
			ID: itemName(it), SizeBytes: it.Size, LastUsed: it.LastUsed,
			Protected: it.Protected, DueReason: string(due[it.ID]),
		}
		if rep.Enabled && rep.Limits.IsSet() && !it.Protected && it.Size > 0 {
			position++
			v.Position = position
		}
		out = append(out, v)
	}
	return out
}

func limitsView(l Limits, diskTotal int64) LimitsView {
	v := LimitsView{
		MaxSizeBytes: l.MaxSize, MinFreeBytes: l.MinFree.Bytes, MinFreePercent: l.MinFree.Percent,
		TTLSeconds: int64(l.TTL / time.Second),
	}
	if l.MinFree.Auto {
		v.MinFreeAuto, v.MinFreeBytes = true, l.MinFree.Required(diskTotal)
	}
	return v
}

func itemView(it Item, reason Reason) ItemView {
	return ItemView{ID: itemName(it), SizeBytes: it.Size, LastUsed: it.LastUsed, Reason: string(reason), ProtectedReason: it.ProtectedReason}
}

// BuildStatus reads the state of every category and the recent events.
func BuildStatus(ctx context.Context, r Reclaimer) StatusView {
	registered := map[Category]bool{}
	for _, cat := range r.Registered() {
		registered[cat] = true
	}
	out := StatusView{Categories: []CategoryView{}, RecentEvents: []EventView{}}
	for _, cat := range Categories {
		cv := CategoryView{Category: string(cat), Available: registered[cat]}
		if cv.Available {
			rep, err := r.Plan(ctx, cat, 0)
			if err != nil {
				cv.Error = err.Error()
			} else {
				cv.Enabled = rep.Enabled
				cv.UsedBytes = rep.Used
				cv.ItemCount = rep.ItemCount
				cv.ProtectedCount = len(rep.Protected)
				cv.Limits = limitsView(rep.Limits, rep.DiskTotal)
				cv.DiskFreeBytes, cv.DiskTotalBytes = rep.DiskFree, rep.DiskTotal
			}
		}
		out.Categories = append(out.Categories, cv)
	}
	for _, ev := range r.Recent() {
		out.RecentEvents = append(out.RecentEvents, EventView{
			Time: ev.Time, Category: string(ev.Category), ID: itemName(ev.Item), SizeBytes: ev.Item.Size,
			LastUsed: ev.Item.LastUsed, Reason: string(ev.Reason),
		})
	}
	return out
}

// Run plans, and when dryRun is false carries out, a reclaim of one category
// with no incoming write. It returns *StorageLimitError when a real run cannot
// meet the limits, ErrCategoryDisabled when a real run is asked for a category
// that is not enabled, and ErrNoCollector for a category with no collector. A
// dry run reports an insufficient plan in the view and returns no error.
func Run(ctx context.Context, r Reclaimer, cat Category, dryRun bool) (PlanView, error) {
	return run(ctx, r, cat, PreviewOptions{}, dryRun)
}

// PreviewOptions change what a dry run answers.
type PreviewOptions struct {
	// Incoming is the size of a write to make room for, in bytes.
	Incoming int64
	// Items asks for the state of every item of the category.
	Items bool
}

// Preview is the dry run of Run for a write that has not happened yet. It
// deletes nothing.
func Preview(ctx context.Context, r Reclaimer, cat Category, o PreviewOptions) (PlanView, error) {
	return run(ctx, r, cat, o, true)
}

func run(ctx context.Context, r Reclaimer, cat Category, o PreviewOptions, dryRun bool) (PlanView, error) {
	view := PlanView{Category: string(cat), DryRun: dryRun, Evict: []ItemView{}, Protected: []ItemView{}, Deleted: []ItemView{}, Skipped: []ItemView{}}
	var (
		rep Report
		err error
	)
	if dryRun {
		rep, err = r.Plan(ctx, cat, o.Incoming)
		view.IncomingBytes = o.Incoming
		view.BytesFreed = rep.Plan.BytesFreed
	} else {
		var res Result
		res, err = r.Reclaim(ctx, cat, 0)
		rep = res.Report
		view.DeletedTotal = len(res.Deleted)
		for _, d := range res.Deleted[:min(len(res.Deleted), MaxListedItems)] {
			view.Deleted = append(view.Deleted, itemView(d.Item, d.Reason))
		}
		for _, sk := range res.Skipped {
			view.Skipped = append(view.Skipped, itemView(sk.Item, sk.Reason))
		}
		for _, f := range res.Failed {
			view.Failed = append(view.Failed, f.Error())
		}
		view.BytesFreed = res.BytesFreed
		if err == nil && !rep.Enabled {
			return view, ErrCategoryDisabled
		}
	}
	var limitErr *StorageLimitError
	if errors.As(err, &limitErr) || errors.Is(err, ErrNoCollector) || (err != nil && len(view.Failed) == 0) {
		return view, err
	}
	view.Enabled = rep.Enabled
	view.Sufficient = rep.Plan.Sufficient
	view.ShortfallBytes = rep.Plan.Shortfall
	view.EvictTotal = len(rep.Plan.Evict)
	for _, e := range rep.Plan.Evict[:min(len(rep.Plan.Evict), MaxListedItems)] {
		view.Evict = append(view.Evict, itemView(e.Item, e.Reason))
	}
	if !rep.Plan.Sufficient {
		view.LimitKind, view.LimitBytes = rep.LimitKind, rep.Limit
		view.KeptBytes, view.LargerThanLimit = rep.Kept, rep.TooLarge
	}
	if o.Items {
		view.Items = itemStatuses(rep)
	}
	view.ProtectedTotal = len(rep.Protected)
	for _, p := range rep.Protected[:min(len(rep.Protected), MaxListedItems)] {
		view.Protected = append(view.Protected, itemView(p, ""))
	}
	return view, nil
}
