// SPDX-License-Identifier: MIT
// Verification of a signature that travels with the artifact, as a file, for
// hosts that cannot reach a registry or the sigstore services.

package cosignverify

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	common "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// VerifyDigest checks that bundleJSON is a signature over the manifest digest
// that satisfies p. It makes no network request: all trust comes from trusted,
// which the host must provision itself. Never take it from the same place as
// the bundle.
func VerifyDigest(p Policy, trusted root.TrustedMaterial, digest v1.Hash, bundleJSON []byte) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrPolicyRejected, err)
	}
	if trusted == nil {
		return fmt.Errorf("%w: missing host trust", ErrPolicyRejected)
	}
	bun := &bundle.Bundle{}
	if err := bun.UnmarshalJSON(bundleJSON); err != nil {
		return fmt.Errorf("cosignverify: parsing bundle JSON: %w: %w", ErrPolicyRejected, err)
	}
	return p.verifyBundle(trusted, digest, bun, digest.String())
}

// VerifyDigest is the package function VerifyDigest with the trust of v: the
// material it was made with, or else the public Sigstore trust root. Trust that
// cannot be loaded is an error, so nothing passes without a verification.
func (v *Verifier) VerifyDigest(digest v1.Hash, bundleJSON []byte) error {
	trusted, err := v.loadTrustedMaterial()
	if err != nil {
		return err
	}
	return VerifyDigest(v.policy, trusted, digest, bundleJSON)
}

// ErrMissingTransparency is a refusal, not verification success. It only
// describes the signature over the supplied artifact digest. It does not
// validate the enclosing ZIP or authorize an install.
var ErrMissingTransparency = fmt.Errorf("%w: no transparency entry", ErrPolicyRejected)

// ErrUnknownAuthority is a publisher refusal, not verified provenance.
var ErrUnknownAuthority = fmt.Errorf("%w: publisher and transparency log unverified", ErrPolicyRejected)

// VerifyManualFileDigest runs ordinary verification first. Only the interactive
// inspector can act on its narrowly classified refusals.
func (v *Verifier) VerifyManualFileDigest(digest v1.Hash, bundleJSON []byte) error {
	trusted, err := v.loadTrustedMaterial()
	if err != nil {
		return err
	}
	refusal := VerifyDigest(v.policy, trusted, digest, bundleJSON)
	if !errors.Is(refusal, ErrPolicyRejected) || !boolOrTrue(v.policy.RequireTLog) {
		return refusal
	}
	// Keep the diagnostic narrower than ordinary verification.
	bun := &bundle.Bundle{}
	if bun.UnmarshalJSON(bundleJSON) != nil || digest.Algorithm != "sha256" || len(digest.Hex) != 2*sha256.Size {
		return refusal
	}
	material := bun.GetVerificationMaterial()
	if material == nil || material.GetTimestampVerificationData() != nil ||
		bun.GetMessageSignature().GetMessageDigest().GetAlgorithm() != common.HashAlgorithm_SHA2_256 {
		return refusal
	}
	if entries := material.GetTlogEntries(); len(entries) != 0 {
		if v.policy.unfamiliarFile(trusted, digest, bun) {
			return ErrUnknownAuthority
		}
		return refusal
	}
	if !v.policy.NotBefore.IsZero() {
		return refusal
	}
	// No signed time: require a currently valid certificate chaining to host
	// trust, with a verified SCT, the expected identity and a valid signature
	// over this digest. Never use a time supplied by the file. Current time
	// cannot establish a signing-time cutoff (excluded above).
	if err := v.policy.checkBundle(trusted, digest, bun, digest.String(), verify.WithCurrentTime(), verify.WithSignedCertificateTimestamps(1)); err != nil {
		return refusal
	}
	return ErrMissingTransparency
}

// ExportBundle reads from its registry the Sigstore bundle that signs
// imageRef, for a later VerifyDigest.
//
// It is not a verification. When the image has several signatures, the policy
// of v selects the one that satisfies it. When none does, or there is only one,
// the first is returned: the host that installs the file judges it, and that
// host can trust publishers that v does not know.
func (v *Verifier) ExportBundle(ctx context.Context, imageRef string) ([]byte, error) {
	ref, err := name.ParseReference(imageRef)
	if err != nil {
		return nil, fmt.Errorf("cosignverify: parse image ref %q: %w", imageRef, err)
	}
	opts := v.remoteOptions(ctx)
	digest, err := resolveDigest(ref, opts)
	if err != nil {
		return nil, err
	}
	var found [][]byte
	var chosen []byte
	err = verifyReferrers(ref, digest, opts, func(bun *bundle.Bundle) error {
		out, err := bun.MarshalJSON()
		if err != nil {
			return fmt.Errorf("cosignverify: encoding bundle: %w", err)
		}
		found = append(found, out)
		// Collect them all first: a single signature needs no trust root.
		return ErrPolicyRejected
	})
	// An unread referrer may be the signature to export.
	outage := !errors.Is(err, ErrPolicyRejected)
	if len(found) > 1 || outage {
		for _, out := range found {
			if v.VerifyDigest(digest, out) == nil {
				chosen = out
				break
			}
		}
	}
	switch {
	case chosen != nil:
		return chosen, nil
	case outage || len(found) == 0:
		return nil, err
	}
	return found[0], nil
}
