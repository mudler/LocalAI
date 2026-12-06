// SPDX-License-Identifier: MIT
package catalog

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/mudler/LocalAI/pkg/credentials"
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

// IndexPublisherError carries a bounded local reason, never verifier/registry text.
// A private path being unavailable is not a definitive signature rejection.
type IndexPublisherError struct {
	code             string
	allowPublicCache bool
}

func (e *IndexPublisherError) Code() string { return e.code }
func (e *IndexPublisherError) Error() string {
	return e.code + ": " + cosignverify.PublisherRefusalMessage(e.code)
}
func (e *IndexPublisherError) Unwrap() error {
	if e.code == "publisher_unavailable" {
		return cosignverify.ErrPublisherUnavailable
	}
	return cosignverify.ErrPolicyRejected
}

// Referrer discovery uses go-containerregistry rather than the ORAS puller.
// Neither client's credential refusal is a verifier outage.
func indexAuthFailure(err error) bool {
	var auth *credentials.AuthError
	var remote *transport.Error
	return errors.As(err, &auth) || errors.As(err, &remote) && (remote.StatusCode == http.StatusUnauthorized || remote.StatusCode == http.StatusForbidden)
}

func (s *Sources) verifyIndex(ctx context.Context, src Source, pinned string) (*cosignverify.PublisherMatch, error) {
	publicErr := verifyLibraryArtifact(ctx, src.Policy, pinned, s.signatureTrust)
	if publicErr == nil || s.indexPublishers == nil || ctx.Err() != nil || indexAuthFailure(publicErr) {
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
		m, err := v.VerifyPublisherImage(ctx, lookup, pinned)
		// Classify transport failures before the store records the audit event.
		if err != nil && !errors.Is(err, cosignverify.ErrPolicyRejected) && !errors.Is(err, cosignverify.ErrPublisherUnavailable) {
			return nil, errors.Join(cosignverify.ErrPublisherUnavailable, err)
		}
		return m, err
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if indexAuthFailure(err) {
			return nil, err
		}
		code := "publisher_unavailable"
		if errors.Is(err, cosignverify.ErrPolicyRejected) {
			code, _ = cosignverify.PublisherReason(err)
		}
		// The public branch can reuse its own previous decision on outage,
		// not after it rejected the artifact. An absent private authority is
		// not evidence against a public signature. Conversely, never mask
		// an applicable private signer's invalid evidence or failed pin.
		fallback := !errors.Is(publicErr, cosignverify.ErrPolicyRejected) && (code == "publisher_unrecognized" || code == "publisher_unavailable")
		return nil, &IndexPublisherError{code: code, allowPublicCache: fallback}
	}
	if match == nil || match.Revision == 0 {
		return nil, &IndexPublisherError{code: "publisher_unavailable"}
	}
	return match, nil
}
