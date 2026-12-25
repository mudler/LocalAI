package reclaim

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/promptcache"
)

// Category names a group of stored items that has its own limits.
type Category string

const (
	// CategoryModels is whole models: weights, projector files and the
	// model YAML. They are deleted together.
	CategoryModels Category = "models"
	// CategoryOutputs is generated files: audio, images and video. The last
	// use of an output is its modification time.
	CategoryOutputs Category = "outputs"
	// CategoryStaging is the temporary files that a distributed worker
	// receives. The last use of a staged file is its modification time.
	CategoryStaging Category = "staging"
)

// Categories lists every category, in a stable order.
var Categories = []Category{CategoryModels, CategoryOutputs, CategoryStaging}

// ParseCategory returns the category with this name.
func ParseCategory(s string) (Category, error) {
	c := Category(strings.ToLower(strings.TrimSpace(s)))
	if slices.Contains(Categories, c) {
		return c, nil
	}
	return "", fmt.Errorf("unknown storage category %q: use models, outputs or staging", s)
}

// Policy decides the order in which items are deleted.
type Policy string

// PolicyLRU deletes the item with the oldest LastUsed first.
const PolicyLRU Policy = "lru"

// DefaultPolicy is the policy of a setting that names none.
const DefaultPolicy = PolicyLRU

// ParsePolicy checks a policy name. An empty name is the default policy.
func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(strings.ToLower(strings.TrimSpace(s))); p {
	case "":
		return DefaultPolicy, nil
	case PolicyLRU:
		return p, nil
	}
	return "", fmt.Errorf("unknown reclaim policy %q: only %q is supported", s, PolicyLRU)
}

// Reason tells why an item is in a plan.
type Reason string

const (
	// ReasonTTL: the item was not used for longer than the time to live.
	ReasonTTL Reason = "ttl"
	// ReasonSizeCap: the category is over its maximum size.
	ReasonSizeCap Reason = "size_cap"
	// ReasonFreeSpace: the disk is under its free-space floor.
	ReasonFreeSpace Reason = "free_space"
)

// SharedPart is bytes that an item holds and that deleting it does not free,
// because another item holds them too, such as a weight file that two models
// use.
type SharedPart struct {
	// Key identifies the shared bytes. Every item that holds them uses the
	// same Key, so the category counts them once.
	Key  string
	Size int64
}

// Item is one thing the reclaimer may delete: a whole model, one generated
// file or one staged file.
type Item struct {
	// ID identifies the item for the caller. It must be unique in a call.
	// It is also the tie-break when two items have the same LastUsed.
	ID string
	// Name is what the API and the events show for the item, when that is
	// not the ID: a file collector uses the path below its directory, so that
	// no absolute path of the server leaves it. Empty means the ID.
	Name string
	// Listing is a mark of the collector for the listing the item came from.
	// Delete gets it back; the reclaim does not read it.
	Listing int64
	// Size is the bytes the item frees when deleted.
	Size int64
	// LastUsed is when the item was last used. It must not be zero: a caller
	// that does not know it passes the install or creation time. BuildPlan
	// refuses a zero value, because a zero time would look older than any
	// time to live and delete the item at once.
	LastUsed time.Time
	// Shared lists the bytes the item holds but would not free. They are part
	// of the space the category uses, once for all items that share them, and
	// they are not part of Size.
	Shared []SharedPart
	// Protected items are never in a plan: a model that is loaded or
	// downloading, a file of a request that is still running.
	Protected bool
	// ProtectedReason is a code for why the item is protected, when the
	// collector knows it. It is empty for an item that is not protected.
	ProtectedReason string
}

// MinFree is the free-space floor of the disk. It is either an amount of
// bytes or a percentage of the disk size, not both. The zero value is no
// floor.
type MinFree struct {
	// Bytes is the floor as an amount.
	Bytes int64
	// Percent is the floor as a share of the disk size, from 0 to 100.
	Percent float64
	// Auto is the floor that the disk prompt cache uses as its low
	// watermark: 15% of the disk, at least 10 GiB and at most 50 GiB. It is
	// the default of the models category, so the staged models of a worker
	// and the prompt cache agree on when a disk is low.
	Auto bool
}

// IsSet reports whether the floor is set.
func (m MinFree) IsSet() bool { return m.Auto || m.Bytes > 0 || m.Percent > 0 }

// Required returns the bytes that must be free on a disk of diskTotal bytes.
// A percentage needs a known disk size: with diskTotal of 0 it gives 0.
func (m MinFree) Required(diskTotal int64) int64 {
	if m.Auto {
		return int64(min(promptcache.LowWatermark(uint64(max(diskTotal, 0))), uint64(math.MaxInt64)))
	}
	if m.Bytes > 0 {
		return m.Bytes
	}
	if m.Percent > 0 && diskTotal > 0 {
		return int64(float64(diskTotal) * m.Percent / 100)
	}
	return 0
}

// Limits are the limits of one category. A zero value of a field switches
// that limit off.
type Limits struct {
	// MaxSize is the most bytes the category may use. 0: no cap.
	MaxSize int64
	// MinFree is the free space the disk must keep.
	MinFree MinFree
	// TTL deletes items not used for longer than this, whatever the other
	// limits say. 0: no time to live.
	TTL time.Duration
}

// IsSet reports whether any limit is set. A category with no limit never
// deletes anything.
func (l Limits) IsSet() bool { return l.MaxSize > 0 || l.MinFree.IsSet() || l.TTL > 0 }

// Input is what BuildPlan needs to know about one category.
type Input struct {
	// Items are the items of the category.
	Items []Item
	// Policy orders the deletions. Empty is the default policy.
	Policy Policy
	// Limits are the limits of the category.
	Limits Limits
	// Used is the bytes the category uses now. A negative value means the
	// sum of the item sizes. Pass an explicit value when the category holds
	// bytes that are not items, such as partial downloads.
	Used int64
	// DiskFree and DiskTotal are the free and the total bytes of the disk
	// the category lives on. They matter only when Limits.MinFree is set.
	DiskFree  int64
	DiskTotal int64
	// Incoming is the bytes of a write that is about to happen. The plan
	// makes room for it: it counts against the size cap and the free space.
	Incoming int64
	// Now is the time the plan is made for. The zero value means time.Now.
	Now time.Time
}

// Eviction is one item of a plan with the reason to delete it.
type Eviction struct {
	Item   Item
	Reason Reason
}

// Plan is an ordered list of deletions.
type Plan struct {
	// Evict lists the items to delete, in the order to delete them: first
	// the items past their time to live, then the others by policy order.
	Evict []Eviction
	// BytesFreed is the sum of the sizes of Evict.
	BytesFreed int64
	// Sufficient is true when deleting everything in Evict meets the size
	// cap and the free-space floor. It is false when protected items, or an
	// Incoming larger than the limit, make that impossible. Evict then still
	// lists everything that could be deleted, so that the caller can decide
	// to delete nothing.
	Sufficient bool
	// Shortfall is how many bytes are still missing when Sufficient is false.
	Shortfall int64
}

// IDs returns the IDs of the items to delete, in order.
func (p Plan) IDs() []string {
	ids := make([]string, len(p.Evict))
	for i, e := range p.Evict {
		ids[i] = e.Item.ID
	}
	return ids
}

// MaxIncoming is the largest write BuildPlan accepts. A size above it is
// not a real size, and a sum with it could wrap around.
const MaxIncoming = math.MaxInt64 / 4

// addSat adds two non-negative numbers and stops at the largest int64 instead
// of wrapping around.
func addSat(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// missing returns how much is needed to get from have, which may be negative,
// to want, which is not.
func missing(want, have int64) int64 {
	switch {
	case have >= want:
		return 0
	case have < 0 && want > math.MaxInt64+have:
		return math.MaxInt64
	}
	return want - have
}

// subSat subtracts b from a and stops at 0.
func subSat(a, b int64) int64 {
	if b >= a {
		return 0
	}
	return a - b
}

// ErrZeroLastUsed is returned for an item with no LastUsed time.
var ErrZeroLastUsed = errors.New("item has no last-used time")

// policyOrder returns the items in the order the policy deletes them: oldest
// first, the ID breaks ties. The plan and the listing of the items both use
// it, so the order a user reads is the order of the deletes.
func policyOrder(items []Item) []Item {
	order := slices.Clone(items)
	slices.SortFunc(order, func(a, b Item) int {
		if c := a.LastUsed.Compare(b.LastUsed); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return order
}

// BuildPlan computes which items to delete. It does no I/O.
func BuildPlan(in Input) (Plan, error) {
	if _, err := ParsePolicy(string(in.Policy)); err != nil {
		return Plan{}, err
	}
	seen := make(map[string]struct{}, len(in.Items))
	var sum int64
	for _, it := range in.Items {
		switch {
		case it.ID == "":
			return Plan{}, errors.New("item has an empty ID")
		case it.Size < 0:
			return Plan{}, fmt.Errorf("item %q has a negative size", it.ID)
		case it.LastUsed.IsZero():
			return Plan{}, fmt.Errorf("item %q: %w", it.ID, ErrZeroLastUsed)
		}
		if _, dup := seen[it.ID]; dup {
			return Plan{}, fmt.Errorf("duplicate item ID %q", it.ID)
		}
		seen[it.ID] = struct{}{}
		sum = addSat(sum, it.Size)
	}
	if in.Incoming > MaxIncoming {
		return Plan{}, fmt.Errorf("incoming bytes %d are out of range: at most %d", in.Incoming, int64(MaxIncoming))
	}
	if in.Incoming < 0 || in.Limits.MaxSize < 0 || in.Limits.TTL < 0 || in.Limits.MinFree.Bytes < 0 ||
		in.Limits.MinFree.Percent < 0 || in.Limits.MinFree.Percent > 100 {
		return Plan{}, errors.New("limits and incoming bytes must not be negative, and a percentage is from 0 to 100")
	}

	plan := Plan{Sufficient: true}
	if !in.Limits.IsSet() {
		return plan, nil
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	used := in.Used
	if used < 0 {
		used = sum
	}

	var rest []Item
	for _, it := range policyOrder(in.Items) {
		// An item of size 0 frees nothing, so deleting it only loses data.
		if it.Protected || it.Size == 0 {
			continue
		}
		if in.Limits.TTL > 0 && now.Sub(it.LastUsed) > in.Limits.TTL {
			plan.Evict = append(plan.Evict, Eviction{Item: it, Reason: ReasonTTL})
			plan.BytesFreed = addSat(plan.BytesFreed, it.Size)
			continue
		}
		rest = append(rest, it)
	}

	requiredFree := in.Limits.MinFree.Required(in.DiskTotal)
	capMissing := func() int64 {
		if in.Limits.MaxSize <= 0 {
			return 0
		}
		return subSat(subSat(addSat(used, in.Incoming), plan.BytesFreed), in.Limits.MaxSize)
	}
	freeMissing := func() int64 {
		if requiredFree <= 0 {
			return 0
		}
		// The free space left after the write may be below zero.
		avail := in.DiskFree - in.Incoming
		if avail > 0 {
			avail = addSat(avail, plan.BytesFreed)
		} else {
			avail += plan.BytesFreed // at most MaxInt64 above a negative number
		}
		return missing(requiredFree, avail)
	}

	for _, it := range rest {
		reason := ReasonSizeCap
		switch {
		case capMissing() > 0:
		case freeMissing() > 0:
			reason = ReasonFreeSpace
		default:
			return plan, nil
		}
		plan.Evict = append(plan.Evict, Eviction{Item: it, Reason: reason})
		plan.BytesFreed = addSat(plan.BytesFreed, it.Size)
	}
	plan.Shortfall = max(capMissing(), freeMissing())
	plan.Sufficient = plan.Shortfall == 0
	return plan, nil
}
