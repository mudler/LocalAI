package diskreclaim

import (
	"context"
	"errors"
	"sort"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

// StagedModelsSource is the staged models tier of a distributed worker. It
// lists the copies of models that the worker fetched from a frontend or a
// shared store, least recently used first, and deletes them through the
// collector that recorded them.
//
// This tier is the only one that ever deletes a model, and only on a worker,
// and only a copy that can be fetched again. The models an administrator
// installed are never a candidate, on a worker or anywhere else: they are the
// only copy. The collector (core/services/reclaim/stagedcollector) is what
// makes the difference, and this source relies on it:
//
//   - it lists only files whose bytes the worker received from a frontend, so
//     a model that was installed on the worker itself, prefetched or written
//     by a backend is not in its record;
//   - it deletes a file only when the frontend answers that it has the file
//     and can send it again;
//   - it deletes nothing while the models directory of the worker may be
//     shared with a frontend or another worker (shared-models mode, a probe
//     file the frontend can see, a presence file of another worker, a worker
//     of an older version), so a hostPath or a shared mount that makes the
//     source of the models the directory of the worker is never touched;
//   - it never deletes a model that is loaded, loading, pinned or serving.
//
// A collector that is switched off lists nothing.
type StagedModelsSource struct {
	Collector reclaim.Collector
	// Enabled reports that the staged models reclaim is switched on for the
	// worker. Nil means on.
	Enabled func() bool
}

// Tier is TierStagedModels.
func (s *StagedModelsSource) Tier() Tier { return TierStagedModels }

// Candidates lists the unprotected staged models, least recently used first.
func (s *StagedModelsSource) Candidates(ctx context.Context) ([]Candidate, error) {
	if s.Enabled != nil && !s.Enabled() {
		return nil, nil
	}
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
			Reason: "least recently used staged copy of a model", Ref: it})
	}
	return out, nil
}

// Delete removes one staged model. The collector looks again that it is not
// loaded, pinned or busy, and that the directory is not shared.
func (s *StagedModelsSource) Delete(ctx context.Context, c Candidate) error {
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
