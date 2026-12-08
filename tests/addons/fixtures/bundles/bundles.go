// SPDX-License-Identifier: MIT
// Package bundles writes signed bundle files and their trust root for specs.
package bundles

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
)

// WriteTrust stores the fixture authority as a trusted_root.json file.
func WriteTrust(path string, a *signing.Authority) error {
	raw, err := a.TrustedRootJSON()
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// Bundle describes one bundle file. Files are the files of the package, the
// manifest included; all are executable.
type Bundle struct {
	Authority        *signing.Authority
	Signer, Issuer   string
	AddonID, Version string
	Library          bundle.Library
	Files            map[string][]byte
	// IdentityRegex and SourceRepository, when set, make the bundle state a
	// pattern instead of the exact Signer.
	IdentityRegex, SourceRepository string
}

// Image is the linux/amd64 package image of files, all executable, as a
// library publishes it.
func Image(files map[string][]byte) (v1.Image, error) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for n, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(data))}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	data := archive.Bytes()
	layer, err := tarball.LayerFromReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	img, err := mutate.AppendLayers(empty.Image, layer)
	if err != nil {
		return nil, err
	}
	cf, err := img.ConfigFile()
	if err != nil {
		return nil, err
	}
	cf.OS, cf.Architecture = "linux", "amd64"
	return mutate.ConfigFile(img, cf)
}

// Write exports b to path as a signed linux/amd64 bundle.
func Write(ctx context.Context, path string, b Bundle) error {
	return write(ctx, b, func(d bundle.Descriptor, content bundle.OCIContent) error {
		return writeSigned(ctx, path, b, d, content, d.Digest[7:])
	})
}

// WritePublisherPair signs the same OCI layout twice with the same authority.
// Only the first signature covers the repository statement.
func WritePublisherPair(ctx context.Context, positive, negative, repo string, b Bundle) error {
	return write(ctx, b, func(d bundle.Descriptor, content bundle.OCIContent) error {
		d.Reference = "oci://" + repo + ":latest"
		digest, err := v1.NewHash(d.Digest)
		if err != nil {
			return err
		}
		statement, err := cosignverify.RepositoryStatement(repo, digest)
		if err != nil {
			return err
		}
		if err = writeSigned(ctx, positive, b, d, content, fmt.Sprintf("%x", sha256.Sum256(statement))); err != nil {
			return err
		}
		return writeSigned(ctx, negative, b, d, content, digest.Hex)
	})
}

func write(ctx context.Context, b Bundle, export func(bundle.Descriptor, bundle.OCIContent) error) error {
	img, err := Image(b.Files)
	if err != nil {
		return err
	}
	server := httptest.NewServer(registry.New())
	defer server.Close()
	ref, err := name.ParseReference(strings.TrimPrefix(server.URL, "http://") + "/sample:latest")
	if err != nil {
		return err
	}
	if err = remote.Write(ref, img); err != nil {
		return err
	}
	digest, err := img.Digest()
	if err != nil {
		return err
	}
	library := b.Library
	library.Issuer, library.Identity = b.Issuer, b.Signer
	if b.IdentityRegex != "" {
		library.Identity, library.IdentityRegex, library.SourceRepository = "", b.IdentityRegex, b.SourceRepository
	}
	return export(bundle.Descriptor{Format: bundle.Format, AddonID: b.AddonID, Version: b.Version, OS: "linux", Arch: "amd64",
		Reference: "oci://" + ref.Name(), Digest: digest.String(), Library: library}, bundle.Remote(ref.Context()))
}

func writeSigned(ctx context.Context, path string, b Bundle, d bundle.Descriptor, content bundle.OCIContent, signedHex string) error {
	sig, err := b.Authority.BundleFor(signedHex, b.Signer, b.Issuer, b.SourceRepository)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err = bundle.Write(ctx, &out, d, content, sig); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o600)
}
