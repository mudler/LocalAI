// SPDX-License-Identifier: MIT
package catalog

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// readVerifiedIndex applies the authority of the actual verification path before
// rows reach any consumer of the shared catalog (including backend installers).
// Enrolling a publisher does not narrow an independently public-verified index.
func readVerifiedIndex(data []byte, match *cosignverify.PublisherMatch) (IndexResult, error) {
	if match != nil {
		return ReadIndex(data, KindAddon)
	}
	return ReadIndex(data, ReadableKinds...)
}

// IndexPublisherStore belongs to the installing owner, not to the catalog.
type IndexPublisherStore interface {
	cosignverify.PublisherAuditor
	PublisherRevision() (uint64, error)
}

func (s *Sources) SetIndexPublishers(store IndexPublisherStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	s.indexPublishers = store
	for id, c := range s.cache {
		if c.indexRevision != 0 {
			delete(s.cache, id)
		}
	}
}

// currentCache is the only read path for resolver entries. Policy storage
// failure also withdraws private rows; a fresh verification can restore them.
// The caller holds s.mu.
func (s *Sources) currentCache(id string) (cached, bool) {
	c, ok := s.cache[id]
	if ok && c.indexRevision != 0 && !s.currentIndexRevision(c.indexRevision) {
		s.revision++
		delete(s.cache, id)
		return cached{}, false
	}
	return c, ok
}
func (s *Sources) currentIndexRevision(want uint64) bool {
	if want == 0 {
		return true
	}
	if s.indexPublishers == nil {
		return false
	}
	rev, err := s.indexPublishers.PublisherRevision()
	return err == nil && rev == want
}

func (s *Sources) verifyIndex(ctx context.Context, src Source, pinned string) (*cosignverify.PublisherMatch, error) {
	publicErr := verifyLibraryArtifact(ctx, src.Policy, pinned, s.signatureTrust)
	if publicErr == nil || s.indexPublishers == nil {
		return nil, publicErr
	}
	// This verifier enforces the configured library policy on the same bundle
	// as the private issuer, identity, scope, SCT and Rekor checks.
	v, err := cosignverify.NewVerifier(src.Policy.CosignPolicy(), nil, nil)
	if err != nil {
		return nil, err
	}
	_, digest, _ := strings.Cut(pinned, "@")
	match, err := s.indexPublishers.AuditPublisherCheck(ctx, src.ID, digest, func(lookup cosignverify.PublisherLookup) (*cosignverify.PublisherMatch, error) {
		return v.VerifyPublisherImage(ctx, lookup, pinned)
	})
	if err != nil {
		_, msg := cosignverify.PublisherReason(err)
		return nil, fmt.Errorf("%w: %s", cosignverify.ErrPolicyRejected, msg)
	}
	return match, nil
}
