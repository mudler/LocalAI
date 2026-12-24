package promptcache

import (
	"context"
	"sort"
	"time"
)

// Why an entry is in the eviction order.
const (
	// EvictStalePartial: a write that was never finished (.cache.tmp past
	// StaleTmpAge).
	EvictStalePartial = "stale_partial"
	// EvictExpired: unused for longer than its time to live.
	EvictExpired = "expired"
	// EvictLRU: the least recently used entry that is still within its time
	// to live.
	EvictLRU = "least_recently_used"
)

// Evictable is one entry in the order a reclaimer should delete.
type Evictable struct {
	Entry
	// Reason is one of the Evict constants.
	Reason string
}

// EvictionOrder lists the entries of the store in the order to delete them
// when the disk needs room: stale partial writes first, then the entries past
// their time to live (oldest first), then the others by last use, oldest
// first. A partial write that is not stale is a write in progress and is
// never listed. The order respects the time to live of p (and p.ModelTTL):
// an entry within its time to live comes only after every expired one.
func EvictionOrder(ctx context.Context, s Store, p Policy) ([]Evictable, error) {
	entries, err := s.List(ctx, "")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	var partial, expired, live []Evictable
	for _, e := range entries {
		age := now.Sub(e.LastUse)
		if e.Partial {
			if age > StaleTmpAge {
				partial = append(partial, Evictable{e, EvictStalePartial})
			}
			continue
		}
		ttl := p.TTL
		if t, ok := p.ModelTTL[e.Model16]; ok {
			ttl = t
		}
		if ttl > 0 && age > ttl {
			expired = append(expired, Evictable{e, EvictExpired})
			continue
		}
		live = append(live, Evictable{e, EvictLRU})
	}
	oldestFirst := func(l []Evictable) {
		sort.SliceStable(l, func(i, j int) bool { return l[i].LastUse.Before(l[j].LastUse) })
	}
	oldestFirst(partial)
	oldestFirst(expired)
	oldestFirst(live)
	return append(append(partial, expired...), live...), nil
}
