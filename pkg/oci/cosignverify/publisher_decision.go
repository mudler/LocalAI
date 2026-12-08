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

// PublisherRefusalMessage resolves only public refusal codes, never success or
// text supplied by an artifact, journal entry or remote owner.
func PublisherRefusalMessage(code string) string { return publisherRefusals[code] }

var publisherRefusals = map[string]string{
	"publisher_unavailable":          "Publisher verification is unavailable.",
	"publisher_repository_scope":     "Repository is not in this publisher’s list.",
	"publisher_source_pin":           "Signature does not match the source signer policy.",
	"publisher_missing_transparency": "Missing transparency evidence.",
	"publisher_repository_binding":   "Signature does not establish an OCI repository for this file.",
	"publisher_unrecognized":         "Publisher not recognized.",
	"publisher_signer_mismatch":      "Signature does not match the publisher issuer or identity.",
	"publisher_digest_mismatch":      "The signed subject does not match the repository and digest of this file.",
	"publisher_invalid_evidence":     "Invalid signature or verification evidence.",
}

// PublisherReason contains only stable codes and local messages. Never expose
// a registry response, certificate identity, or local path as a refusal.
func PublisherReason(err error) (code, message string) {
	var signer *verify.ErrNoMatchingCertificateIdentity
	switch {
	case err == nil:
		return "verified", "Publisher verified."
	case errors.Is(err, ErrPublisherUnavailable):
		code = "publisher_unavailable"
	case errors.Is(err, ErrRepositoryScope):
		code = "publisher_repository_scope"
	case errors.Is(err, ErrPublisherSourcePin):
		code = "publisher_source_pin"
	case errors.Is(err, ErrMissingTransparency):
		code = "publisher_missing_transparency"
	case errors.Is(err, ErrRepositoryBinding):
		code = "publisher_repository_binding"
	case errors.Is(err, ErrPublisherUnrecognized):
		code = "publisher_unrecognized"
	case errors.As(err, &signer):
		code = "publisher_signer_mismatch"
	case errors.Is(err, ErrPublisherDigest):
		code = "publisher_digest_mismatch"
	default:
		code = "publisher_invalid_evidence"
	}
	return code, PublisherRefusalMessage(code)
}

// PublisherCheck operates on exactly one policy snapshot. An owner store
// implements PublisherAuditor to persist its generation even on refusals with
// no matching profile (including an empty policy).
type PublisherCheck func(PublisherLookup) (*PublisherMatch, error)
type PublisherAuditor interface {
	AuditPublisherCheck(context.Context, string, string, PublisherCheck) (*PublisherMatch, error)
}
