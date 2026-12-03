// SPDX-License-Identifier: MIT
package bundle

import (
	"context"
	"io"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/LocalAI/pkg/oci"
)

// Remote serves the content of a package from its repository in a registry,
// with the registry credentials of the host.
func Remote(repo name.Repository, opts ...remote.Option) OCIContent {
	return registryContent{repo, append([]remote.Option{remote.WithAuthFromKeychain(credentials.Keychain()), remote.WithTransport(credentials.Guard(remote.DefaultTransport)), remote.WithUserAgent(oci.UserAgent())}, opts...)}
}

type registryContent struct {
	repo name.Repository
	opts []remote.Option
}

func (r registryContent) with(ctx context.Context) []remote.Option {
	return append([]remote.Option{remote.WithContext(ctx)}, r.opts...)
}

func (r registryContent) Manifest(ctx context.Context, digest v1.Hash) ([]byte, error) {
	desc, err := remote.Get(r.repo.Digest(digest.String()), r.with(ctx)...)
	if err != nil {
		return nil, err
	}
	return desc.Manifest, nil
}

func (r registryContent) Blob(ctx context.Context, digest v1.Hash) (io.ReadCloser, error) {
	layer, err := remote.Layer(r.repo.Digest(digest.String()), r.with(ctx)...)
	if err != nil {
		return nil, err
	}
	return layer.Compressed()
}
