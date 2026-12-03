// SPDX-License-Identifier: MIT
// Package bundles writes signed bundle files and their trust root for specs.
package bundles

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// WriteTrust stores the fixture authority as a trusted_root.json file.
func WriteTrust(path string, a *signing.Authority) error {
	logs := func(in map[string]*root.TransparencyLog) (map[string]*root.TransparencyLog, error) {
		for id, l := range in {
			raw, err := hex.DecodeString(id)
			if err != nil {
				return nil, err
			}
			l.ID, l.HashFunc, l.SignatureHashFunc, l.BaseURL = raw, crypto.SHA256, crypto.SHA256, "https://log.invalid"
			if l.ValidityPeriodStart.IsZero() {
				l.ValidityPeriodStart = time.Now().Add(-time.Hour)
			}
		}
		return in, nil
	}
	cas := a.FulcioCertificateAuthorities()
	for _, c := range cas {
		if ca, ok := c.(*root.FulcioCertificateAuthority); ok {
			ca.URI, ca.ValidityPeriodStart = "https://ca.invalid", time.Now().Add(-time.Hour)
		}
	}
	ct, err := logs(a.CTLogs())
	if err != nil {
		return err
	}
	rekor, err := logs(a.RekorLogs())
	if err != nil {
		return err
	}
	tr, err := root.NewTrustedRoot(root.TrustedRootMediaType01, cas, ct, nil, rekor)
	if err != nil {
		return err
	}
	raw, err := tr.MarshalJSON()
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
	sig, err := b.Authority.BundleFor(digest.Hex, b.Signer, b.Issuer, b.SourceRepository)
	if err != nil {
		return err
	}
	library := b.Library
	library.Issuer, library.Identity = b.Issuer, b.Signer
	if b.IdentityRegex != "" {
		library.Identity, library.IdentityRegex, library.SourceRepository = "", b.IdentityRegex, b.SourceRepository
	}
	var out bytes.Buffer
	if err = bundle.Write(ctx, &out, bundle.Descriptor{Format: bundle.Format, AddonID: b.AddonID, Version: b.Version, OS: "linux", Arch: "amd64",
		Reference: "oci://" + ref.Name(), Digest: digest.String(), Library: library}, bundle.Remote(ref.Context()), sig); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o600)
}
