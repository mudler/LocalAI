// SPDX-License-Identifier: MIT
package cosignverify

import (
	"context"
	"errors"
	"fmt"

	"github.com/sigstore/sigstore-go/pkg/verify"
)

var (
	ErrPublisherUnavailable = errors.New("publisher policy unavailable")
	ErrPublisherSourcePin   = fmt.Errorf("%w: source signer policy mismatch", ErrPolicyRejected)
	ErrPublisherDigest      = fmt.Errorf("%w: signed digest does not match the repository statement", ErrPolicyRejected)
)

// PublisherReason contains only stable codes and local messages. Never expose
// a registry response, certificate identity, or local path as a refusal.
func PublisherReason(err error) (code, message string) {
	var signer *verify.ErrNoMatchingCertificateIdentity
	switch {
	case err == nil:
		return "verified", "Publisher verified."
	case errors.Is(err, ErrPublisherUnavailable):
		return "publisher_unavailable", "Publisher verification is unavailable."
	case errors.Is(err, ErrRepositoryScope):
		return "publisher_repository_scope", "Repository is not in this publisher’s list."
	case errors.Is(err, ErrPublisherSourcePin):
		return "publisher_source_pin", "Signature does not match the source signer policy."
	case errors.Is(err, ErrMissingTransparency):
		return "publisher_missing_transparency", "Missing transparency evidence."
	case errors.Is(err, ErrRepositoryBinding):
		return "publisher_repository_binding", "Signature does not establish an OCI repository for this file."
	case errors.Is(err, ErrPublisherUnrecognized):
		return "publisher_unrecognized", "Publisher not recognized."
	case errors.As(err, &signer):
		return "publisher_signer_mismatch", "Signature does not match the publisher issuer or identity."
	case errors.Is(err, ErrPublisherDigest):
		return "publisher_digest_mismatch", "The signed subject does not match the repository and digest of this file."
	default:
		return "publisher_invalid_evidence", "Invalid signature or verification evidence."
	}
}

// PublisherCheck operates on exactly one policy snapshot. An owner store
// implements PublisherAuditor to persist its generation even on refusals with
// no matching profile (including an empty policy).
type PublisherCheck func(PublisherLookup) (*PublisherMatch, error)
type PublisherAuditor interface {
	AuditPublisherCheck(context.Context, string, string, PublisherCheck) (*PublisherMatch, error)
}
