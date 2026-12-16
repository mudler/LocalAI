// SPDX-License-Identifier: MIT

// Package bundle defines the signed bundle: one zip file that carries a signed
// add-on package for one platform, so that a host can install it later with no
// registry. It holds a descriptor, the Sigstore bundle of the signature and an
// OCI layout with the signed index (or manifest) byte for byte, the manifest of
// one platform and its blobs.
//
// The file is hostile input. Open proves that the content hangs together: every
// blob matches its name and every blob is reached from the digest of the
// descriptor. It does not check the signature. Only a caller that verifies
// Signature over Descriptor().Digest, with trust of its own, may trust the
// content or anything the descriptor says.
package bundle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

// DescriptorName and SignatureName are the two files at the root of a bundle
// that are not part of the OCI layout.
const (
	DescriptorName, SignatureName = "localai-bundle.json", "signature.sigstore.json"
)

// Format is the version of the descriptor.
const Format = 1

// DefaultMaxBytes and DefaultMaxFiles are the limits of Open when the caller
// gives none. They are the limits of an add-on package.
const (
	DefaultMaxBytes int64 = 512 << 20
	DefaultMaxFiles       = 10000
)

const (
	layoutName    = "oci-layout"
	indexName     = "index.json"
	blobPrefix    = "blobs/sha256/"
	layoutContent = `{"imageLayoutVersion":"1.0.0"}`
	// The JSON files are read into memory, so each has a bound of its own.
	maxDescriptorBytes = 64 << 10
	maxJSONBytes       = 4 << 20
)

// Codes of an Error. Those that a zip of an add-on can also earn have the same
// value there.
const (
	CodeBadZip          = "bad_zip"
	CodeUnsafePath      = "unsafe_path"
	CodeUnsupportedType = "unsupported_entry"
	CodeTooLarge        = "too_large"
	CodeTooManyFiles    = "too_many_files"
	CodeRatio           = "compression_ratio"
	CodeBadBundle       = "bad_bundle"
	CodeDigestMismatch  = "digest_mismatch"
	CodeWrongPlatform   = "wrong_platform"
)

// Error is a refusal of a bundle. Its text holds nothing but digests and
// platform names that passed a check, so it is safe to show.
type Error struct{ Code, Msg string }

func (e *Error) Error() string { return e.Msg }

func refuse(code, format string, a ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// Library is the library the package came from, and the signer it requires.
type Library struct {
	ID               string `json:"id"`
	URL              string `json:"url"`
	Channel          string `json:"channel,omitempty"`
	Issuer           string `json:"issuer"`
	Identity         string `json:"identity,omitempty"`
	IdentityRegex    string `json:"identityRegex,omitempty"`
	SourceRepository string `json:"sourceRepository,omitempty"`
}

// Descriptor is localai-bundle.json. Nothing signs it: it says what the maker
// of the file claims.
type Descriptor struct {
	Format  int    `json:"format"`
	AddonID string `json:"addonId"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	// Reference is the artifact as the library lists it.
	Reference string `json:"reference"`
	// Digest is the digest the signature covers: the index, or the manifest
	// when the package has no index.
	Digest  string  `json:"digest"`
	Library Library `json:"library"`
}

var (
	digestRE   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	platformRE = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	blobRE     = regexp.MustCompile(`^blobs/sha256/[0-9a-f]{64}$`)
)

func (d Descriptor) check() error {
	switch {
	case d.Format != Format:
		return refuse(CodeBadBundle, "The bundle has a format this version does not read")
	case !contract.ValidAddonID(d.AddonID) || d.Version == "":
		return refuse(CodeBadBundle, "The bundle names no valid add-on and version")
	case !platformRE.MatchString(d.OS) || !platformRE.MatchString(d.Arch):
		return refuse(CodeBadBundle, "The bundle names no valid platform")
	case !strings.HasPrefix(d.Reference, "oci://") || !digestRE.MatchString(d.Digest):
		return refuse(CodeBadBundle, "The bundle names no valid image reference and digest")
	case d.Library.ID == "" || d.Library.URL == "" || d.Library.Issuer == "" || (d.Library.Identity == "" && d.Library.IdentityRegex == ""):
		return refuse(CodeBadBundle, "The bundle names no library and signer")
	}
	return nil
}

// OCIContent gives the content of one package by digest. A registry and an
// opened bundle both provide it. The caller of Write checks what it returns,
// so an implementation need not.
type OCIContent interface {
	// Manifest returns the bytes of an index or an image manifest exactly as
	// they were signed.
	Manifest(ctx context.Context, digest v1.Hash) ([]byte, error)
	// Blob opens a config or a layer as it is stored, still compressed.
	Blob(ctx context.Context, digest v1.Hash) (io.ReadCloser, error)
}

// document holds the fields of an index and of an image manifest that the
// bundle follows. Other fields stay in the raw bytes.
type document struct {
	MediaType types.MediaType `json:"mediaType"`
	Manifests []v1.Descriptor `json:"manifests"`
	Config    *v1.Descriptor  `json:"config"`
	Layers    []v1.Descriptor `json:"layers"`
}

func (d document) isIndex() bool { return d.Manifests != nil }

// mediaType is the type of the document, which an OCI document may leave out.
func (d document) mediaType() types.MediaType {
	switch {
	case d.MediaType != "":
		return d.MediaType
	case d.isIndex():
		return types.OCIImageIndex
	}
	return types.OCIManifestSchema1
}

func parseDocument(raw []byte) (document, error) {
	var d document
	if len(raw) > maxJSONBytes || json.Unmarshal(raw, &d) != nil {
		return d, refuse(CodeBadBundle, "A manifest of the bundle cannot be read")
	}
	if d.isIndex() == (d.Config != nil) || (d.isIndex() && d.Layers != nil) {
		return d, refuse(CodeBadBundle, "A manifest of the bundle is neither an index nor an image manifest")
	}
	return d, nil
}

// graph is the part of a package that one bundle carries.
type graph struct {
	root         v1.Descriptor
	rootRaw      []byte
	manifest     v1.Descriptor
	manifestRaw  []byte
	manifestType types.MediaType
	config       v1.Descriptor
	layers       []v1.Descriptor
}

// resolve follows digests from the signed one to the config and the layers of
// the platform of d. Every manifest it reads is hashed against the digest that
// led to it, so nothing here depends on the content being honest.
func resolve(ctx context.Context, d Descriptor, c OCIContent) (graph, error) {
	var g graph
	read := func(digest v1.Hash) ([]byte, document, error) {
		raw, err := c.Manifest(ctx, digest)
		if err != nil {
			return nil, document{}, err
		}
		if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != digest.Hex {
			return nil, document{}, refuse(CodeDigestMismatch, "The content of %s does not match its digest", digest)
		}
		doc, err := parseDocument(raw)
		return raw, doc, err
	}
	rootHash, err := v1.NewHash(d.Digest)
	if err != nil {
		return g, refuse(CodeBadBundle, "The bundle names no valid digest")
	}
	raw, doc, err := read(rootHash)
	if err != nil {
		return g, err
	}
	g.rootRaw = raw
	g.root = v1.Descriptor{MediaType: doc.mediaType(), Digest: rootHash, Size: int64(len(raw))}
	g.manifest, g.manifestRaw = g.root, raw
	if doc.isIndex() {
		// The first match, as the install from a registry takes it.
		var child *v1.Descriptor
		for i, m := range doc.Manifests {
			if m.Platform != nil && m.Platform.OS == d.OS && m.Platform.Architecture == d.Arch {
				child = &doc.Manifests[i]
				break
			}
		}
		if child == nil {
			return g, refuse(CodeWrongPlatform, "The signed index holds no image for %s/%s", d.OS, d.Arch)
		}
		if child.Digest.Algorithm != "sha256" {
			return g, refuse(CodeBadBundle, "A digest of the package is not sha256")
		}
		raw, doc, err = read(child.Digest)
		if err != nil {
			return g, err
		}
		if doc.isIndex() || child.Size != int64(len(raw)) {
			return g, refuse(CodeBadBundle, "The platform entry of the index does not name an image manifest of that size")
		}
		g.manifest, g.manifestRaw = *child, raw
	}
	g.manifestType = doc.mediaType()
	g.config, g.layers = *doc.Config, doc.Layers
	for _, b := range append([]v1.Descriptor{g.config}, g.layers...) {
		if b.Digest.Algorithm != "sha256" || !digestRE.MatchString(b.Digest.String()) || b.Size < 0 {
			return g, refuse(CodeBadBundle, "A blob of the package has no sha256 digest and size")
		}
	}
	if g.config.Size > maxJSONBytes {
		return g, refuse(CodeTooLarge, "The image config is too large")
	}
	return g, nil
}

// checkConfig refuses an image whose config is for another platform than the
// descriptor says, which for a package with no index is the only statement of
// its platform that the signature covers.
func checkConfig(d Descriptor, raw []byte) error {
	var cfg v1.ConfigFile
	if json.Unmarshal(raw, &cfg) != nil || !platformRE.MatchString(cfg.OS) || !platformRE.MatchString(cfg.Architecture) {
		return refuse(CodeBadBundle, "The image config names no platform")
	}
	if cfg.OS != d.OS || cfg.Architecture != d.Arch {
		return refuse(CodeWrongPlatform, "The image is for %s/%s, not for %s/%s", cfg.OS, cfg.Architecture, d.OS, d.Arch)
	}
	return nil
}

// verifiedReader fails at the end of a stream that does not have the size and
// digest announced for it, and as soon as it grows past the size.
type verifiedReader struct {
	r      io.ReadCloser
	h      hash.Hash
	digest v1.Hash
	left   int64
}

func verified(r io.ReadCloser, digest v1.Hash, size int64) io.ReadCloser {
	return &verifiedReader{r: r, h: sha256.New(), digest: digest, left: size}
}

func (v *verifiedReader) Read(p []byte) (int, error) {
	n, err := v.r.Read(p)
	v.h.Write(p[:n])
	v.left -= int64(n)
	if v.left < 0 || (errors.Is(err, io.EOF) && (v.left != 0 || hex.EncodeToString(v.h.Sum(nil)) != v.digest.Hex)) {
		return 0, refuse(CodeDigestMismatch, "The content of %s does not match its digest", v.digest)
	}
	return n, err
}

func (v *verifiedReader) Close() error { return v.r.Close() }

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Write writes the bundle of the platform d.OS/d.Arch of the package that
// d.Digest names, with sig as its signature. It does not verify sig. The same
// input gives the same bytes. On an error out holds a partial file.
func Write(ctx context.Context, out io.Writer, d Descriptor, img OCIContent, sig []byte) error {
	if err := d.check(); err != nil {
		return err
	}
	if len(sig) == 0 || len(sig) > maxJSONBytes {
		return refuse(CodeBadBundle, "A bundle needs a signature of at most %d MiB", maxJSONBytes>>20)
	}
	g, err := resolve(ctx, d, img)
	if err != nil {
		return err
	}
	descriptor, err := json.Marshal(d)
	if err != nil {
		return err
	}
	index, err := json.Marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: []v1.Descriptor{g.root}})
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	// Entries are stored as they are: layers are compressed already, and the
	// rest is small.
	create := func(name string) (io.Writer, error) {
		h := &zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		h.SetMode(fs.FileMode(0o644))
		return zw.CreateHeader(h)
	}
	put := func(name string, data []byte) error {
		w, err := create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{DescriptorName, descriptor}, {SignatureName, sig}, {layoutName, []byte(layoutContent)}, {indexName, index}, {blobPrefix + g.root.Digest.Hex, g.rootRaw}} {
		if err = put(f.name, f.data); err != nil {
			return err
		}
	}
	written := map[string]bool{g.root.Digest.Hex: true}
	if !written[g.manifest.Digest.Hex] {
		written[g.manifest.Digest.Hex] = true
		if err = put(blobPrefix+g.manifest.Digest.Hex, g.manifestRaw); err != nil {
			return err
		}
	}
	for i, b := range append([]v1.Descriptor{g.config}, g.layers...) {
		if written[b.Digest.Hex] {
			continue
		}
		written[b.Digest.Hex] = true
		rc, err := img.Blob(ctx, b.Digest)
		if err != nil {
			return err
		}
		err = func() error {
			defer func() { _ = rc.Close() }()
			w, err := create(blobPrefix + b.Digest.Hex)
			if err != nil {
				return err
			}
			var config bytes.Buffer
			if i == 0 {
				w = io.MultiWriter(w, &config)
			}
			if _, err = io.Copy(w, contextReader{ctx, verified(rc, b.Digest, b.Size)}); err != nil {
				return err
			}
			if i == 0 {
				return checkConfig(d, config.Bytes())
			}
			return nil
		}()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

// Is reports whether the file claims to be a signed bundle, so that a caller
// can choose how to read it. A broken bundle, one with no signature included,
// is still one: Open refuses it, and it is never read as an unsigned package.
func Is(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer func() { _ = zr.Close() }()
	found := false
	for _, f := range zr.File {
		switch f.Name {
		case zipformat.ManifestName:
			return false
		case DescriptorName:
			found = true
		}
	}
	return found
}

// Bundle is an opened signed bundle. It holds no open file.
type Bundle struct {
	descriptor Descriptor
	signature  []byte
	layout     *Layout
}

// Descriptor returns what the file claims about itself.
func (b *Bundle) Descriptor() Descriptor { return b.descriptor }

// Signature returns the Sigstore bundle, not verified.
func (b *Bundle) Signature() []byte { return bytes.Clone(b.signature) }

// Layout returns the OCI content of the bundle.
func (b *Bundle) Layout() *Layout { return b.layout }

// Layout reads the OCI content of an opened bundle. Every read of a blob
// checks its digest again, since the file may have changed since Open.
type Layout struct {
	path      string
	graph     graph
	manifests map[v1.Hash][]byte
	sizes     map[v1.Hash]int64
}

var _ OCIContent = (*Layout)(nil)

// Root describes the signed index or manifest.
func (l *Layout) Root() v1.Descriptor { return l.graph.root }

// Manifest returns the signed index or manifest, or the platform manifest.
func (l *Layout) Manifest(_ context.Context, digest v1.Hash) ([]byte, error) {
	raw, ok := l.manifests[digest]
	if !ok {
		return nil, refuse(CodeBadBundle, "The bundle holds no manifest %s", digest)
	}
	return bytes.Clone(raw), nil
}

type entryReader struct {
	io.ReadCloser
	file io.Closer
}

func (e entryReader) Close() error { return errors.Join(e.ReadCloser.Close(), e.file.Close()) }

// Blob opens a config or a layer. The reader fails at its end when the bytes
// do not match the digest, so a caller must read to the end before it uses
// them.
func (l *Layout) Blob(_ context.Context, digest v1.Hash) (io.ReadCloser, error) {
	size, ok := l.sizes[digest]
	if !ok {
		return nil, refuse(CodeBadBundle, "The bundle holds no blob %s", digest)
	}
	zr, err := zip.OpenReader(l.path)
	if err != nil {
		return nil, refuse(CodeBadZip, "The file cannot be read")
	}
	for _, f := range zr.File {
		if f.Name != blobPrefix+digest.Hex {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			break
		}
		return entryReader{verified(rc, digest, size), zr}, nil
	}
	_ = zr.Close()
	return nil, refuse(CodeBadZip, "The file cannot be read")
}

// Open reads the bundle at path and checks all of it except the signature.
// maxBytes caps the file and the sum of its entries, maxFiles the number of
// entries; zero takes the defaults.
func Open(path string, maxBytes int64, maxFiles int) (*Bundle, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, refuse(CodeBadZip, "The file is not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, refuse(CodeTooLarge, "The file is larger than the %d byte limit", maxBytes)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, refuse(CodeBadZip, "The file is not a zip archive")
	}
	defer func() { _ = zr.Close() }()
	entries, err := checkEntries(zr.File, maxBytes, maxFiles)
	if err != nil {
		return nil, err
	}

	small := func(name string, limit int64) ([]byte, error) {
		f, ok := entries[name]
		if !ok {
			return nil, refuse(CodeBadBundle, "The bundle has no %s", name)
		}
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > uint64(limit) {
			return nil, refuse(CodeBadBundle, "%s of the bundle is empty or too large", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, refuse(CodeBadZip, "The zip cannot be read")
		}
		defer func() { _ = rc.Close() }()
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil || uint64(len(b)) != f.UncompressedSize64 {
			return nil, refuse(CodeBadZip, "The zip is damaged")
		}
		return b, nil
	}

	out := &Bundle{}
	raw, err := small(DescriptorName, maxDescriptorBytes)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&out.descriptor) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, refuse(CodeBadBundle, "%s is not a valid descriptor", DescriptorName)
	}
	d := out.descriptor
	if err = d.check(); err != nil {
		return nil, err
	}
	if out.signature, err = small(SignatureName, maxJSONBytes); err != nil {
		return nil, err
	}
	if raw, err = small(layoutName, maxDescriptorBytes); err != nil {
		return nil, err
	}
	var version struct {
		Version string `json:"imageLayoutVersion"`
	}
	if json.Unmarshal(raw, &version) != nil || version.Version != "1.0.0" {
		return nil, refuse(CodeBadBundle, "%s is not an OCI layout of version 1.0.0", layoutName)
	}
	if raw, err = small(indexName, maxJSONBytes); err != nil {
		return nil, err
	}
	var index v1.IndexManifest
	if json.Unmarshal(raw, &index) != nil || len(index.Manifests) != 1 || index.Manifests[0].Digest.String() != d.Digest {
		return nil, refuse(CodeBadBundle, "%s must list the digest of the descriptor and nothing else", indexName)
	}

	layout := &Layout{path: path, manifests: map[v1.Hash][]byte{}, sizes: map[v1.Hash]int64{}}
	source := &zipContent{manifest: func(h v1.Hash) ([]byte, error) {
		if _, ok := entries[blobPrefix+h.Hex]; !ok {
			return nil, refuse(CodeDigestMismatch, "The bundle lacks the blob %s", h)
		}
		b, err := small(blobPrefix+h.Hex, maxJSONBytes)
		if err == nil {
			layout.manifests[h] = b
		}
		return b, err
	}}
	g, err := resolve(context.Background(), d, source)
	if err != nil {
		return nil, err
	}
	layout.graph = g

	used := map[string]bool{blobPrefix + g.root.Digest.Hex: true, blobPrefix + g.manifest.Digest.Hex: true}
	for i, b := range append([]v1.Descriptor{g.config}, g.layers...) {
		name := blobPrefix + b.Digest.Hex
		f, ok := entries[name]
		if !ok || f.UncompressedSize64 != uint64(b.Size) {
			return nil, refuse(CodeDigestMismatch, "The bundle lacks the blob %s or has it with another size", b.Digest)
		}
		layout.sizes[b.Digest] = b.Size
		if used[name] && i > 0 {
			continue
		}
		used[name] = true
		rc, err := f.Open()
		if err != nil {
			return nil, refuse(CodeBadZip, "The zip cannot be read")
		}
		var config bytes.Buffer
		var sink io.Writer = io.Discard
		if i == 0 {
			sink = &config
		}
		_, err = io.Copy(sink, verified(rc, b.Digest, b.Size))
		_ = rc.Close()
		if err != nil {
			var be *Error
			if errors.As(err, &be) {
				return nil, be
			}
			return nil, refuse(CodeBadZip, "The zip is damaged")
		}
		if i == 0 {
			if err = checkConfig(d, config.Bytes()); err != nil {
				return nil, err
			}
		}
	}
	for name := range entries {
		if strings.HasPrefix(name, blobPrefix) && !used[name] {
			return nil, refuse(CodeDigestMismatch, "The bundle holds a blob that its package does not name")
		}
	}
	out.layout = layout
	return out, nil
}

// zipContent serves the manifests of a zip that is being opened.
type zipContent struct {
	manifest func(v1.Hash) ([]byte, error)
}

func (z *zipContent) Manifest(_ context.Context, h v1.Hash) ([]byte, error) { return z.manifest(h) }

func (z *zipContent) Blob(context.Context, v1.Hash) (io.ReadCloser, error) {
	return nil, errors.New("not read through this path")
}

// checkEntries applies the zip safety rules of an add-on zip and accepts only
// the names a bundle has.
func checkEntries(files []*zip.File, maxBytes int64, maxFiles int) (map[string]*zip.File, error) {
	if len(files) > maxFiles {
		return nil, refuse(CodeTooManyFiles, "The zip holds too many files")
	}
	entries := map[string]*zip.File{}
	folded := map[string]bool{}
	var total uint64
	for _, f := range files {
		n, safe := zipformat.CleanName(f)
		if !safe {
			return nil, refuse(CodeUnsafePath, "The zip holds an unsafe file path")
		}
		if folded[strings.ToLower(n)] {
			return nil, refuse(CodeUnsafePath, "The zip holds a path twice")
		}
		folded[strings.ToLower(n)] = true
		mode := f.Mode()
		if mode.IsDir() && (n == "blobs" || n == "blobs/sha256") {
			continue
		}
		known := n == DescriptorName || n == SignatureName || n == layoutName || n == indexName || blobRE.MatchString(n)
		if !mode.IsRegular() || strings.HasSuffix(f.Name, "/") || !known {
			return nil, refuse(CodeUnsupportedType, "The zip holds a link, a special file or a file that no bundle has")
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, refuse(CodeBadZip, "The zip uses an unsupported compression method")
		}
		if f.UncompressedSize64 > uint64(maxBytes)-total {
			return nil, refuse(CodeTooLarge, "The files of the zip are larger than the %d byte limit", maxBytes)
		}
		total += f.UncompressedSize64
		if zipformat.OverRatio(f) {
			return nil, refuse(CodeRatio, "A file of the zip compresses far more than a real package does")
		}
		entries[n] = f
	}
	return entries, nil
}
