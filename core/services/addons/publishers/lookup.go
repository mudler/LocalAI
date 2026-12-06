// SPDX-License-Identifier: MIT
package publishers

import (
	"context"
	"slices"

	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// LookupPublishers uses the snapshot generation, not the record creation time:
// a result from before a removal must not be usable for a later commit.
func (s *Store) LookupPublishers(ctx context.Context, repo string) ([]cosignverify.PublisherProfile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrUnavailable
	}
	snap, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	var out []cosignverify.PublisherProfile
	for _, p := range snap.Profiles {
		if slices.Contains(p.Repositories, repo) {
			out = append(out, cosignverify.PublisherProfile{ID: p.ID, Revision: snap.Revision, Issuer: p.Issuer, Identity: p.Identity, Repositories: p.Repositories, TrustedRootJSON: p.TrustedRoot})
		}
	}
	return out, nil
}

// AcquirePublisher fences a final commit against removal. Release immediately
// after the final durable publication, including on failure.
func (s *Store) AcquirePublisher(ctx context.Context, match cosignverify.PublisherMatch) (func(), error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	s.guard.RLock()
	unlock := s.guard.RUnlock
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	snap, err := s.Snapshot()
	if err != nil {
		unlock()
		return nil, err
	}
	if snap.Revision == match.Revision {
		for _, p := range snap.Profiles {
			if p.ID == match.ProfileID && slices.Contains(p.Repositories, match.Repository) {
				return unlock, nil
			}
		}
	}
	unlock()
	return nil, ErrChanged
}
