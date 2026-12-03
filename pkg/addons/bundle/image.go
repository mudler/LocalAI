// SPDX-License-Identifier: MIT
package bundle

import (
	"context"
	"io"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// Image returns the image of the platform of the bundle, so that the code
// that unpacks an image from a registry can unpack this one. A layer reader
// fails at its end when the bytes do not match the digest.
func (l *Layout) Image() (v1.Image, error) {
	return partial.CompressedToImage(layoutImage{l})
}

type layoutImage struct{ l *Layout }

func (i layoutImage) MediaType() (types.MediaType, error) { return i.l.graph.manifestType, nil }

func (i layoutImage) RawManifest() ([]byte, error) {
	return i.l.Manifest(context.Background(), i.l.graph.manifest.Digest)
}

func (i layoutImage) RawConfigFile() ([]byte, error) {
	rc, err := i.l.Blob(context.Background(), i.l.graph.config.Digest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

func (i layoutImage) LayerByDigest(h v1.Hash) (partial.CompressedLayer, error) {
	for _, d := range append([]v1.Descriptor{i.l.graph.config}, i.l.graph.layers...) {
		if d.Digest == h {
			return layoutLayer{i.l, d}, nil
		}
	}
	return nil, refuse(CodeBadBundle, "The bundle holds no layer %s", h)
}

type layoutLayer struct {
	l *Layout
	d v1.Descriptor
}

func (y layoutLayer) Digest() (v1.Hash, error)            { return y.d.Digest, nil }
func (y layoutLayer) Size() (int64, error)                { return y.d.Size, nil }
func (y layoutLayer) MediaType() (types.MediaType, error) { return y.d.MediaType, nil }
func (y layoutLayer) Compressed() (io.ReadCloser, error) {
	return y.l.Blob(context.Background(), y.d.Digest)
}
