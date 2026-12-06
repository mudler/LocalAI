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
	return snapshotLookup(snap).LookupPublishers(ctx, repo)
}

type snapshotLookup Snapshot

func (snap snapshotLookup) LookupPublishers(ctx context.Context, _ string) ([]cosignverify.PublisherProfile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The verifier enforces membership after authentication. Filtering by the
	// hint here makes a recognized signer out of scope look like an unknown CA.
	out := make([]cosignverify.PublisherProfile, 0, len(snap.Profiles))
	for _, p := range snap.Profiles {
		out = append(out, cosignverify.PublisherProfile{ID: p.ID, Revision: snap.Revision, Issuer: p.Issuer, Identity: p.Identity, Repositories: p.Repositories, TrustedRootJSON: p.TrustedRoot})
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
			if p.ID == match.ProfileID && p.Issuer == match.Issuer && p.Identity == match.Identity && slices.Contains(p.Repositories, match.Repository) {
				return unlock, nil
			}
		}
	}
	unlock()
	return nil, ErrChanged
}
