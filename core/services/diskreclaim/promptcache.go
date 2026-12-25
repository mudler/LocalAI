package diskreclaim

import (
	"context"

	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// PromptCacheSource is the prompt cache tier: stale partial writes, then the
// entries past their time to live, then the least recently used entries.
// A write in progress is never listed.
type PromptCacheSource struct {
	Store pc.Store
	// Policy gives the time to live of the node. Nil: no time to live, so
	// only stale partial writes come first.
	Policy func() pc.Policy
}

// Tier is TierPromptCache.
func (s *PromptCacheSource) Tier() Tier { return TierPromptCache }

// Candidates lists the entries in the order to delete them.
func (s *PromptCacheSource) Candidates(ctx context.Context) ([]Candidate, error) {
	var p pc.Policy
	if s.Policy != nil {
		p = s.Policy()
	}
	order, err := pc.EvictionOrder(ctx, s.Store, p)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(order))
	for _, e := range order {
		out = append(out, Candidate{
			ID:   e.Backend + "/" + e.ModelDir + "/" + e.Name,
			Size: e.Size, LastUsed: e.LastUse, Reason: e.Reason, Ref: e.Key,
		})
	}
	return out, nil
}

// Delete removes one entry. A write that finished or an entry used again
// since the listing is not looked at again: the cache holds only disposable
// copies, and the backend expects files to disappear at any time.
func (s *PromptCacheSource) Delete(ctx context.Context, c Candidate) error {
	key, ok := c.Ref.(pc.Key)
	if !ok {
		return nil
	}
	return s.Store.Delete(ctx, key)
}
