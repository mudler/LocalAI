// SPDX-License-Identifier: MIT
package bundle

import (
	"context"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// VerifyPublisher checks a repository statement over the root that Open
// authenticated against the entire OCI layout. The descriptor only suggests
// the repository; a different suggestion changes the required signed bytes.
func (b *Bundle) VerifyPublisher(ctx context.Context, lookup cosignverify.PublisherLookup, pins ...cosignverify.Policy) (*cosignverify.PublisherMatch, error) {
	raw := strings.TrimPrefix(b.descriptor.Reference, "oci://")
	ref, err := name.ParseReference(raw)
	if err != nil || !strings.HasPrefix(raw, ref.Context().Name()) {
		return nil, cosignverify.ErrRepositoryBinding
	}
	repo := ref.Context().Name()
	tail := strings.TrimPrefix(raw, repo)
	if tail != "" && tail != ":"+ref.Identifier() && tail != "@"+b.Layout().Root().Digest.String() {
		return nil, cosignverify.ErrRepositoryBinding
	}
	return cosignverify.VerifyPublisherFile(ctx, lookup, repo, b.Layout().Root().Digest, b.signature, pins...)
}
