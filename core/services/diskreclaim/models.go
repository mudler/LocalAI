package diskreclaim

import (
	"context"
	"errors"
	"sort"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

// ModelsSource is the models tier. It lists the installed models that a
// collector of the storage reclaim package does not protect (a model that is
// loaded, pinned or busy is protected), least recently used first, and
// deletes them through the same collector, so the configuration loader and
// the other bookkeeping stay consistent. The Reclaimer runs it only when the
// administrator switched the tier on.
type ModelsSource struct {
	Collector reclaim.Collector
}

// Tier is TierModels.
func (s *ModelsSource) Tier() Tier { return TierModels }

// Candidates lists the unprotected models, least recently used first.
func (s *ModelsSource) Candidates(ctx context.Context) ([]Candidate, error) {
	items, err := s.Collector.Items(ctx)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].LastUsed.Equal(items[j].LastUsed) {
			return items[i].LastUsed.Before(items[j].LastUsed)
		}
		return items[i].ID < items[j].ID
	})
	var out []Candidate
	for _, it := range items {
		if it.Protected || it.Size <= 0 {
			continue
		}
		out = append(out, Candidate{ID: it.ID, Size: it.Size, LastUsed: it.LastUsed,
			Reason: "least recently used model", Ref: it})
	}
	return out, nil
}

// Delete removes one model. The collector looks again that it is not loaded,
// pinned or busy.
func (s *ModelsSource) Delete(ctx context.Context, c Candidate) error {
	it, ok := c.Ref.(reclaim.Item)
	if !ok {
		return nil
	}
	err := s.Collector.Delete(ctx, it)
	if errors.Is(err, reclaim.ErrSkipped) {
		return ErrSkipped
	}
	return err
}
