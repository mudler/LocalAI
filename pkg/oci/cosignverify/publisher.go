// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	distref "github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	sb "github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// PublisherLookup returns current owner-reviewed records, not artifact input.
// A repository hint may narrow the results but never authenticates the file.
// Return an error, not stale records, if current policy cannot be established.
type PublisherLookup interface {
	LookupPublishers(context.Context, string) ([]PublisherProfile, error)
}
type PublisherProfile struct {
	ID               string
	Revision         uint64
	Issuer, Identity string
	Repositories     []string
	TrustedRootJSON  []byte
}
type PublisherMatch struct {
	// Exact issuer and identity checked against this profile's certificate policy.
	Issuer         string `json:"issuer,omitempty"`
	Identity       string `json:"identity,omitempty"`
	ProfileID      string `json:"profileId"`
	Revision       uint64 `json:"revision"`
	Repository     string `json:"repository"`
	Digest         string `json:"digest"`
	EvidenceDigest string `json:"evidenceDigest"`
}

var (
	ErrRepositoryBinding     = fmt.Errorf("%w: signature does not establish an OCI repository for this file", ErrPolicyRejected)
	ErrRepositoryScope       = fmt.Errorf("%w: repository is not in this publisher’s list", ErrPolicyRejected)
	ErrPublisherUnrecognized = fmt.Errorf("%w: publisher not recognized", ErrPolicyRejected)
)

// RepositoryStatement is the exact byte string signed by a detached publisher.
// Both variable fields are validated single-line canonical names. No JSON
// parsing, optional fields, multiple subjects or URI equivalence is involved.
func RepositoryStatement(repo string, digest v1.Hash) ([]byte, error) {
	r, err := distref.ParseNamed(repo)
	if err != nil || !distref.IsNameOnly(r) || r.Name() != repo || distref.Domain(r) != strings.ToLower(distref.Domain(r)) {
		return nil, ErrRepositoryBinding
	}
	h, err := v1.NewHash(digest.String())
	if err != nil || h.Algorithm != "sha256" {
		return nil, fmt.Errorf("%w: invalid subject digest", ErrPolicyRejected)
	}
	return []byte("localai-oci-repository/v1\n" + repo + "\n" + h.String() + "\n"), nil
}

// VerifyPublisherFile verifies the reconstructed repository statement against
// one profile and every independent signer pin, using the same evidence.
func VerifyPublisherFile(ctx context.Context, lookup PublisherLookup, repo string, digest v1.Hash, evidence []byte, pins ...Policy) (*PublisherMatch, error) {
	statement, err := RepositoryStatement(repo, digest)
	if err != nil {
		return nil, err
	}
	signed := v1.Hash{Algorithm: "sha256", Hex: fmt.Sprintf("%x", sha256.Sum256(statement))}
	return verifyPublisher(ctx, lookup, repo, digest, signed, evidence, pins)
}

// VerifyPublisherImage requires a digest pin. The caller must pull and check
// that same digest, never re-resolve a tag after verification.
func (v *Verifier) VerifyPublisherImage(ctx context.Context, lookup PublisherLookup, pinned string) (*PublisherMatch, error) {
	ref, err := name.NewDigest(pinned, name.StrictValidation)
	if err != nil {
		return nil, err
	}
	digest, err := v1.NewHash(ref.DigestStr())
	if err != nil {
		return nil, err
	}
	repo := ref.Context().Name()
	if _, err = RepositoryStatement(repo, digest); err != nil {
		return nil, err
	}
	// One read of the records for all signatures, so each is judged against
	// the same revision.
	if lookup != nil {
		lookup = &lookupOnce{PublisherLookup: lookup}
	}
	var match *PublisherMatch
	// The match, with its signer and evidence digest, comes from the bundle
	// that passed: verifyPublisher sees one bundle at a time.
	err = verifyReferrers(ref, digest, v.remoteOptions(ctx), func(bun *sb.Bundle) error {
		raw, err := bun.MarshalJSON()
		if err != nil {
			return err
		}
		match, err = verifyPublisher(ctx, lookup, repo, digest, digest, raw, []Policy{v.policy})
		return err
	})
	if err != nil {
		return nil, err
	}
	return match, nil
}

// lookupOnce keeps the first answer of a PublisherLookup, for one repository.
type lookupOnce struct {
	PublisherLookup
	done     bool
	profiles []PublisherProfile
	err      error
}

func (l *lookupOnce) LookupPublishers(ctx context.Context, repo string) ([]PublisherProfile, error) {
	if !l.done {
		l.profiles, l.err = l.PublisherLookup.LookupPublishers(ctx, repo)
		l.done = true
	}
	return l.profiles, l.err
}

func verifyPublisher(ctx context.Context, lookup PublisherLookup, repo string, artifact, signed v1.Hash, raw []byte, pins []Policy) (*PublisherMatch, error) {
	if lookup == nil {
		return nil, ErrPublisherUnrecognized
	}
	profiles, err := lookup.LookupPublishers(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPublisherUnavailable, err)
	}
	b := new(sb.Bundle)
	if err = b.UnmarshalJSON(raw); err != nil {
		return nil, fmt.Errorf("%w: invalid signature bundle: %w", ErrPolicyRejected, err)
	}
	for _, pin := range pins {
		if err := pin.Validate(); err != nil {
			return nil, fmt.Errorf("%w: invalid source policy: %w", ErrPolicyRejected, err)
		}
	}
	leaf, err := b.VerificationContent()
	if err != nil || leaf.Certificate() == nil {
		return nil, fmt.Errorf("%w: missing signing certificate", ErrPolicyRejected)
	}
	var failures []error
	for _, p := range profiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p.Revision == 0 || p.ID == "" || p.Issuer == "" || p.Identity == "" {
			return nil, ErrPublisherUnavailable
		}
		tr, err := root.NewTrustedRootFromJSON(p.TrustedRootJSON)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid stored root: %w", ErrPublisherUnavailable, err)
		}
		if unfamiliarIssuer(tr, leaf.Certificate()) {
			continue
		}
		profile := Policy{Issuer: p.Issuer, Identity: p.Identity}
		if len(b.GetVerificationMaterial().GetTlogEntries()) == 0 {
			// Classify missing log evidence only if the other evidence is valid.
			if err = profile.checkBundle(tr, signed, b, repo, verify.WithCurrentTime(), verify.WithSignedCertificateTimestamps(1)); err != nil {
				failures = append(failures, err)
				continue
			}
			return nil, ErrMissingTransparency
		}
		if artifact != signed {
			msg := b.GetMessageSignature()
			if msg == nil {
				return nil, ErrRepositoryBinding
			}
			// A digest hint is not authenticated. Only classify the mismatch
			// after checking the signature and log over what was actually signed.
			advertised := hex.EncodeToString(msg.GetMessageDigest().GetDigest())
			if advertised != signed.Hex {
				h, err := v1.NewHash("sha256:" + advertised)
				if err != nil {
					return nil, ErrPolicyRejected
				}
				if err = profile.verifyBundle(tr, h, b, repo); err != nil {
					failures = append(failures, err)
					continue
				}
				if advertised == artifact.Hex {
					return nil, ErrRepositoryBinding
				}
				return nil, ErrPublisherDigest
			}
		}
		if err = profile.verifyBundle(tr, signed, b, repo); err != nil {
			failures = append(failures, err)
			continue
		}
		if !slices.Contains(p.Repositories, repo) {
			failures = append(failures, ErrRepositoryScope)
			continue
		}
		for _, pin := range pins {
			if err = pin.verifyBundle(tr, signed, b, repo); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrPublisherSourcePin, err)
			}
		}
		return &PublisherMatch{Issuer: p.Issuer, Identity: p.Identity, ProfileID: p.ID, Revision: p.Revision, Repository: repo, Digest: artifact.String(), EvidenceDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(raw))}, nil
	}
	if len(failures) > 0 {
		return nil, errors.Join(failures...)
	}
	return nil, ErrPublisherUnrecognized
}
