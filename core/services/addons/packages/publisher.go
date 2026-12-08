// SPDX-License-Identifier: MIT
package packages

import (
	"context"

	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// Only the custom branch is audited. For uploads the descriptor is untrusted:
// record the local-file source, never its claimed library ID or URL.
func (i *Installer) checkPublisher(ctx context.Context, source, digest string, check cosignverify.PublisherCheck) (*cosignverify.PublisherMatch, error) {
	var match *cosignverify.PublisherMatch
	var err error
	if store, ok := i.Publishers.(cosignverify.PublisherAuditor); ok {
		match, err = store.AuditPublisherCheck(ctx, source, digest, check)
	} else {
		match, err = check(i.Publishers)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		code, msg := cosignverify.PublisherReason(err)
		return nil, fileErr(code, "%s", msg)
	}
	return match, nil
}
