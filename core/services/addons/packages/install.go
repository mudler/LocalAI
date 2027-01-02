// SPDX-License-Identifier: MIT
// Package packages stages trusted distributions. Publication never activates code.
package packages

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/oci"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// Progress is one report of a Stage. Phase is "verifying" (the signature),
// "download" (Bytes of Total read so far; Total is zero when the size is not
// known) and "verified" (Bytes is the size of the extracted tree).
type Progress struct {
	Phase string
	Bytes int64
	Total int64
}

// progressInterval bounds how often a download reports its bytes, so a fast
// local registry does not flood the caller with one report per read.
const progressInterval = 250 * time.Millisecond

// progressReader reports the bytes read through it. done is the count of the
// layers read before this one, so the report covers the whole package.
type progressReader struct {
	r           io.Reader
	done, total int64
	read        int64
	last        time.Time
	report      func(Progress)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if now := time.Now(); n > 0 && now.Sub(p.last) >= progressInterval {
		p.last = now
		p.report(Progress{Phase: "download", Bytes: p.done + p.read, Total: p.total})
	}
	return n, err
}

// Root must be a private owner-controlled directory, never addon-writable data.
// Catalog and Host are trusted owner configuration, not request payloads.
type Installer struct {
	// SignatureTrust is optional host-provisioned trust, never catalog/artifact input.
	// Nil preserves public Sigstore TUF trust and all signature requirements.
	SignatureTrust root.TrustedMaterial
	// Publishers supplies current scoped alternatives to public trust. A lookup alone permits staging, not publication.
	Publishers cosignverify.PublisherLookup
	// AcquirePublisher obtains an owner read lease on the exact current match, serialized against removal. Release must remain valid until called.
	AcquirePublisher func(context.Context, cosignverify.PublisherMatch) (release func(), err error)
	Root             string
	Catalog          catalog.Catalog
	Host             contract.HostCompatibility
	// Lookup resolves the tag of a mutable entry to a digest. Nil asks the
	// registry; tests replace it.
	Lookup    catalog.DigestLookup
	MaxBytes  int64
	MaxFiles  int
	writeFile func(string, os.FileMode) (fileWriter, error)
}

func (i *Installer) byteLimit() int64 {
	if i.MaxBytes > 0 {
		return i.MaxBytes
	}
	return catalog.DefaultMaxBytes(catalog.KindAddon)
}
func (i *Installer) fileLimit() int {
	if i.MaxFiles > 0 {
		return i.MaxFiles
	}
	return 10000
}
func (i *Installer) Stage(ctx context.Context, r catalog.Release, progress func(Progress)) (out StagedPackage, err error) {
	if e := ctx.Err(); e != nil {
		return out, e
	}
	selection := r.Selection
	if selection == "" {
		selection = r.Version
	}
	trusted, e := i.Catalog.Resolve(ctx, r.SourceID, r.ID, selection)
	if e != nil {
		return out, e
	}
	// Do not accept a caller's substituted artifact, policy, source or digest.
	r.Selection = selection
	// An add-on library names its signer exactly, or by a pattern together
	// with the source repository. A shared signing workflow matches a pattern
	// for every repository that calls it, so a pattern alone is refused.
	if !r.Policy.ValidForAddon() || r.EntryKind() != catalog.KindAddon {
		return out, refused("the library entry has no valid add-on signer policy", nil)
	}
	// The entry says what the package needs. A host that is too old refuses
	// before it downloads anything; the manifest is checked again below.
	if need := r.Requires.FeatureLevel; need > i.Host.EffectiveFeatureLevel() {
		return out, &contract.FeatureLevelRefusal{Need: need, Host: i.Host.EffectiveFeatureLevel()}
	}
	if !r.Equal(trusted) || (r.Digest == "" && !r.Mutable) || r.OS != i.Host.OS || r.Arch != i.Host.Arch {
		return out, refused("the release does not match its library entry or this platform", nil)
	}
	// A mutable entry (a development image) has no digest in the library. The
	// same helper as for backends resolves its tag to a digest here; from then
	// on the install is the pinned path and the receipt records that digest.
	// Only an OCI artifact can be mutable.
	if r.Mutable {
		pin, e := catalog.Pin(ctx, r, i.Lookup)
		if e != nil {
			return out, refused("resolving the tag of the development build", e)
		}
		r.Digest = pin.Digest
	}
	root, dir, e := i.newStageDir()
	if e != nil {
		return out, e
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	report := func(Progress) {}
	if progress != nil {
		report = progress
	}
	x := &extraction{seen: map[string]bool{}}
	var publisher *cosignverify.PublisherMatch
	verification := "sha256"
	if strings.HasPrefix(r.Artifact, "oci://") {
		ref, e := name.ParseReference(strings.TrimPrefix(r.Artifact, "oci://"))
		if e != nil {
			return out, refused("parsing the artifact reference", e)
		}
		pinned := ref.Context().Digest(r.Digest).Name()
		transport := boundTransport{ctx: ctx, base: credentials.Guard(httpclient.New().Transport), allowLoopbackHTTP: r.AllowLoopbackHTTP}
		if r.Policy.RequireSignature {
			report(Progress{Phase: "verifying"})
			verifier, e := cosignverify.NewVerifier(r.Policy.CosignPolicy(), nil, transport)
			if i.SignatureTrust != nil {
				verifier, e = cosignverify.NewVerifierWithTrustedMaterial(r.Policy.CosignPolicy(), nil, transport, i.SignatureTrust)
			}
			if e != nil {
				return out, refused("setting up the signature check", e)
			}
			if e = verifier.VerifyImage(ctx, pinned); e != nil {
				if i.Publishers == nil {
					return out, refused("signature check", e)
				}
				publisher, e = i.checkPublisher(ctx, r.SourceID, r.Digest, func(lookup cosignverify.PublisherLookup) (*cosignverify.PublisherMatch, error) {
					return verifier.VerifyPublisherImage(ctx, lookup, pinned)
				})
				if e != nil {
					return out, e
				}
			}
			verification = "sha256+sigstore"
		}
		img, e := oci.GetImage(pinned, r.OS+"/"+r.Arch, nil, transport)
		if e != nil {
			return out, refused("fetching the image", e)
		}
		want, e := expectedImageDigest(pinned, r, transport)
		if e != nil {
			return out, refused("reading the image digest", e)
		}
		digest, e := img.Digest()
		if e != nil || digest.String() != want {
			return out, refused("the image digest does not match the library entry", e)
		}
		cfg, e := img.ConfigFile()
		if e != nil || cfg.OS != r.OS || cfg.Architecture != r.Arch {
			return out, refused("the image platform does not match the library entry", e)
		}
		if x.bytes, e = i.extractImage(ctx, img, dir, report); e != nil {
			return out, e
		}
	} else {
		// HTTP archives have a catalog-pinned SHA256. Sigstore image signatures are
		// not archive signatures; fail closed instead of silently dropping policy.
		if r.Policy.RequireSignature {
			return out, refused("an archive cannot carry an image signature", nil)
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, r.Artifact, nil)
		if e != nil {
			return out, refused("building the archive request", e)
		}
		// The archive is pinned by its SHA256, so a redirect changes where
		// the bytes come from and never what is accepted; only the release
		// download hosts and the library's own are followed (see
		// catalog.RedirectOptions).
		var library catalog.Source
		if i.Catalog.Sources != nil {
			library, _ = i.Catalog.Sources.Configured(r.SourceID)
		}
		opts := catalog.RedirectOptions(library, r.Artifact)
		if archiveTransport != nil {
			opts = append(opts, httpclient.WithTransport(archiveTransport))
		}
		resp, e := httpclient.New(opts...).Do(req)
		if e != nil {
			return out, refused("downloading the archive", e)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != 200 {
			return out, refused(fmt.Sprintf("the archive download answered HTTP %d", resp.StatusCode), nil)
		}
		total := max(resp.ContentLength, 0)
		report(Progress{Phase: "download", Total: total})
		f, e := i.download(ctx, &progressReader{r: resp.Body, total: total, report: report}, r.Digest, root)
		if e != nil {
			return out, e
		}
		if fi, e := f.Stat(); e == nil {
			report(Progress{Phase: "download", Bytes: fi.Size(), Total: max(total, fi.Size())})
		}
		defer func() { _ = os.Remove(f.Name()) }()
		defer func() { _ = f.Close() }()
		if e = i.extract(ctx, f, dir, x); e != nil {
			return out, e
		}
	}
	m, images, skillFiles, e := i.inspectStage(dir, false)
	if e != nil {
		return out, e
	}
	// A mutable entry names a moving tag, so the version the library shows is a
	// label; the package says which build it is, and the digest pins it.
	if m.ID != r.ID || (!r.Mutable && m.Version != r.Version) {
		return out, refused(fmt.Sprintf("the package is %s %s, the library entry %s %s", m.ID, m.Version, r.ID, r.Version), nil)
	}
	if _, e = os.Lstat(filepath.Join(dir, "receipt.json")); !os.IsNotExist(e) {
		return out, refused("the package carries a receipt.json", nil)
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	report(Progress{Phase: "verified", Bytes: x.bytes})
	signer := ""
	var policy *catalog.VerificationPolicy
	if verification == "sha256+sigstore" {
		verified := r.Policy
		policy = &verified
		if publisher != nil {
			verification = PublisherVerification
			signer = r.Policy.SignerLabel()
		} else if !catalog.IsOfficialSource(r.SourceID, r.SourceURL) {
			signer = r.Policy.SignerLabel()
		}
	}
	var indexPublisher *cosignverify.PublisherMatch
	if match := trusted.IndexPublisher(); match.Revision != 0 {
		indexPublisher = &match
	}
	return StagedPackage{&stagedState{owner: i, dir: dir, receipt: PackageReceipt{IndexPublisher: indexPublisher, Publisher: publisher, Digest: r.Digest, SourceID: r.SourceID, SourceURL: r.SourceURL, Channel: r.Channel, Selection: selection, Reference: r.Artifact, Verification: verification, Signer: signer, Policy: policy, Manifest: m, Icon: images.icon, Glyph: images.glyph, Skills: skillFiles}}}, nil
}

// newStageDir makes the private package folder when it is missing and a new
// stage folder in it.
func (i *Installer) newStageDir() (root, dir string, err error) {
	root, e := filepath.Abs(i.Root)
	if e != nil || i.Root == "" {
		return "", "", refused("the package folder path", e)
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		return "", "", e
	}
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", "", refused("the package folder is not a plain folder", e)
	}
	// On Windows, which has no mode bits, the folder is made private to the
	// current user (a new folder has the access control list of its parent).
	if _, e = fsperm.RequirePrivate(root, info); e != nil {
		return "", "", refused("the package folder must be private to the LocalAI user", e)
	}
	dir, e = os.MkdirTemp(root, "stage-")
	return root, dir, e
}

// extractImage downloads the layers of img, checks each against its digest and
// unpacks them into dir, within the file and byte limits. It returns the size
// of the expanded layers. The download files go next to dir. A registry image
// and the image of a signed bundle both come through here.
func (i *Installer) extractImage(ctx context.Context, img v1.Image, dir string, report func(Progress)) (int64, error) {
	root := filepath.Dir(dir)
	x := &extraction{seen: map[string]bool{}}
	layers, e := img.Layers()
	if e != nil || len(layers) > i.fileLimit() {
		return 0, refused("reading the image layers", e)
	}
	// The sizes are read first so every report carries the total.
	var total int64
	sizes := make([]int64, len(layers))
	for n, layer := range layers {
		size, e := layer.Size()
		if e != nil || size < 0 || size > i.byteLimit()-total {
			return 0, refused("a layer size is unreadable or over the size limit", e)
		}
		sizes[n] = size
		total += size
	}
	report(Progress{Phase: "download", Total: total})
	var downloaded int64
	for n, layer := range layers {
		size := sizes[n]
		h, e := layer.Digest()
		if e != nil || h.Algorithm != "sha256" {
			return 0, refused("a layer digest is not sha256", e)
		}
		rc, e := layer.Compressed()
		if e != nil {
			return 0, refused("downloading a layer", e)
		}
		f, e := i.download(ctx, &progressReader{r: rc, done: downloaded, total: total, report: report}, h.String(), root)
		_ = rc.Close()
		downloaded += size
		report(Progress{Phase: "download", Bytes: downloaded, Total: total})
		if e != nil {
			return 0, e
		}
		e = func() error {
			defer func() { _ = os.Remove(f.Name()) }()
			defer func() { _ = f.Close() }()
			gz, e := gzip.NewReader(f)
			if e != nil {
				return e
			}
			defer func() { _ = gz.Close() }()
			return i.extract(ctx, gz, dir, x)
		}()
		if e != nil {
			return 0, e
		}
	}
	return x.bytes, nil
}

// inspectStage reads and checks the staged tree: the manifest against the
// host, the declared executable, UI assets, icon and skills. Both the library
// path and the local file path end here, so one set of rules applies.
// stagedImages are the verified images of a staged package.
type stagedImages struct{ icon, glyph *PackageIcon }

func (i *Installer) inspectStage(dir string, signedBundle bool) (contract.Manifest, stagedImages, []PackageSkill, error) {
	manifestPath := filepath.Join(dir, "manifest.json")
	manifestInfo, e := os.Lstat(manifestPath)
	if e != nil || !manifestInfo.Mode().IsRegular() || manifestInfo.Size() > contract.DefaultLimits().ManifestBytes {
		return contract.Manifest{}, stagedImages{}, nil, ErrPackage
	}
	b, e := os.ReadFile(manifestPath) // #nosec G304 -- path is under the add-on state root and is built from validated identifiers, never from a request
	if e != nil {
		return contract.Manifest{}, stagedImages{}, nil, e
	}
	m, e := contract.ParseManifest(b)
	if e != nil {
		return contract.Manifest{}, stagedImages{}, nil, e
	}
	if m.LibrarySources != nil && !signedBundle {
		return contract.Manifest{}, stagedImages{}, nil, fmt.Errorf("librarySources requires a verified signed bundle")
	}
	if e = contract.ValidateManifest(m, i.Host); e != nil {
		return contract.Manifest{}, stagedImages{}, nil, e
	}
	// A theme add-on has no executable: its colours are in the manifest.
	var assets []string
	if !m.IsTheme() {
		assets = append(assets, m.Executable)
	}
	if u := m.Capabilities.UI; u != nil {
		assets = append(assets, u.Entry)
		assets = append(assets, u.CSS...)
	}
	// A Windows process cannot read Unix mode bits back from disk. When it
	// stages for another OS, which only a test does since the host OS is the
	// running OS, the executable is taken from the manifest.
	modeBitsUnreadable := goruntime.GOOS == "windows" && i.Host.OS != "windows"
	for _, asset := range assets {
		info, e := os.Lstat(filepath.Join(dir, filepath.FromSlash(asset)))
		if e != nil || !info.Mode().IsRegular() || (asset == m.Executable && !modeBitsUnreadable && !runnable(goruntime.GOOS, info, asset, m.RunsInWSL())) {
			return contract.Manifest{}, stagedImages{}, nil, ErrPackage
		}
	}
	var images stagedImages
	if u := m.Capabilities.UI; u != nil && u.Icon != "" {
		if images.icon, e = verifyIcon(dir, u.Icon); e != nil {
			return contract.Manifest{}, stagedImages{}, nil, e
		}
	}
	if u := m.Capabilities.UI; u != nil && u.Glyph != "" {
		if images.glyph, e = verifyImage(dir, u.Glyph, contract.GlyphTypes); e != nil {
			return contract.Manifest{}, stagedImages{}, nil, e
		}
	}
	skillFiles, e := verifySkills(dir, m)
	if e != nil {
		return contract.Manifest{}, stagedImages{}, nil, e
	}
	return m, images, skillFiles, nil
}

// verifyIcon opens the declared icon inside the staged package without
// following links, bounds its size and checks that its bytes have the
// signature of the declared type. An icon that cannot be served as an
// immutable image is a package error, never a warning.
func verifyIcon(dir, name string) (*PackageIcon, error) {
	return verifyImage(dir, name, contract.IconTypes)
}

// verifyImage is verifyIcon for an image whose extension is one of types.
func verifyImage(dir, name string, types map[string]string) (*PackageIcon, error) {
	media := types[strings.ToLower(filepath.Ext(name))]
	if media == "" || !filepath.IsLocal(name) {
		return nil, ErrPackage
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, ErrPackage
	}
	defer func() { _ = root.Close() }()
	info, e := root.Lstat(name)
	if e != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > contract.MaxIconBytes {
		return nil, ErrPackage
	}
	f, e := root.Open(name)
	if e != nil {
		return nil, ErrPackage
	}
	defer func() { _ = f.Close() }()
	b, e := io.ReadAll(io.LimitReader(f, contract.MaxIconBytes+1))
	if e != nil || int64(len(b)) != info.Size() {
		return nil, ErrPackage
	}
	signature := false
	switch media {
	case "image/png":
		signature = bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		signature = bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff})
	case "image/webp":
		signature = len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
	}
	if !signature {
		return nil, ErrPackage
	}
	sum := sha256.Sum256(b)
	return &PackageIcon{Path: name, Digest: fmt.Sprintf("sha256:%x", sum), Size: int64(len(b)), MediaType: media}, nil
}
func (i *Installer) download(ctx context.Context, r io.Reader, digest, root string) (f *os.File, err error) {
	f, err = os.CreateTemp(root, "download-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(contextReader{ctx, r}, i.byteLimit()+1))
	if e != nil {
		return f, e
	}
	if n > i.byteLimit() || fmt.Sprintf("sha256:%x", h.Sum(nil)) != digest {
		return f, refused("the download does not match its digest or is over the size limit", nil)
	}
	_, err = f.Seek(0, 0)
	return f, err
}

// go-containerregistry creates its own client, so redirects are decided here.
// Registries such as quay.io answer a blob GET with a redirect to a CDN. That
// one case is followed: the request must be a GET of a digest-pinned blob, the
// target must pass the same scheme and host rules as a direct request, and the
// registry credential is never sent to the target. Any other redirect is
// refused, so credentials cannot follow to another origin. The caller still
// verifies the digest of the bytes it receives.
// archiveTransport replaces the transport of an archive download in tests, so
// a redirect to an allowed host can be served in process. Nil in production.
var archiveTransport http.RoundTripper

type boundTransport struct {
	ctx               context.Context
	base              http.RoundTripper
	allowLoopbackHTTP bool
}

// maxBlobRedirects bounds a CDN redirect chain.
const maxBlobRedirects = 3

// allowed applies the scheme rule: https always, plaintext http only to a
// loopback address and only when the source opted in.
func (t boundTransport) allowed(u *url.URL) bool {
	if u.Host == "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		ip := net.ParseIP(u.Hostname())
		return t.allowLoopbackHTTP && ip != nil && ip.IsLoopback()
	}
	return false
}

// pinnedBlob reports whether the request is a GET of /v2/<name>/blobs/sha256:<hex>.
func pinnedBlob(req *http.Request) bool {
	if req.Method != http.MethodGet {
		return false
	}
	p := req.URL.Path
	i := strings.LastIndex(p, "/blobs/sha256:")
	if !strings.HasPrefix(p, "/v2/") || i < 0 {
		return false
	}
	hex := p[i+len("/blobs/sha256:"):]
	if len(hex) != 64 {
		return false
	}
	for _, c := range hex {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (t boundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.allowed(req.URL) {
		return nil, ErrPackage
	}
	follow := pinnedBlob(req)
	cur := req.Clone(t.ctx)
	for hops := 0; ; hops++ {
		resp, e := t.base.RoundTrip(cur)
		if e != nil || resp.StatusCode < 300 || resp.StatusCode >= 400 {
			return resp, e
		}
		loc, le := resp.Location()
		_ = resp.Body.Close()
		if !follow || hops >= maxBlobRedirects || le != nil || !t.allowed(loc) {
			return nil, ErrPackage
		}
		next, ne := http.NewRequestWithContext(t.ctx, http.MethodGet, loc.String(), nil)
		if ne != nil {
			return nil, ErrPackage
		}
		next.Header.Set("User-Agent", req.Header.Get("User-Agent"))
		cur = next
	}
}

// expectedImageDigest returns the digest the fetched platform image must have.
// The pinned digest names what the signature covers. For a single manifest it
// is the image digest. For an image index it is the index digest, and the image
// to install is the child the index lists for the release platform. An index
// that does not list that platform is refused.
func expectedImageDigest(pinned string, r catalog.Release, rt http.RoundTripper) (string, error) {
	ref, err := name.ParseReference(pinned)
	if err != nil {
		return "", err
	}
	desc, err := remote.Get(ref, remote.WithTransport(rt), remote.WithAuthFromKeychain(credentials.Keychain()))
	if err != nil {
		return "", err
	}
	if desc.Digest.String() != r.Digest {
		return "", ErrPackage
	}
	if !desc.MediaType.IsIndex() {
		return r.Digest, nil
	}
	index, err := desc.ImageIndex()
	if err != nil {
		return "", err
	}
	manifest, err := index.IndexManifest()
	if err != nil {
		return "", err
	}
	for _, child := range manifest.Manifests {
		if child.Platform != nil && child.Platform.OS == r.OS && child.Platform.Architecture == r.Arch {
			return child.Digest.String(), nil
		}
	}
	return "", ErrPackage
}

// runnable reports whether the executable of a package can run on goos.
// Windows has no execute bit: there the name must end in .exe, which is what
// makes a file a program for Windows (a Windows package names its executable
// so). Other systems need the owner execute bit. The executable of a
// package that runs in WSL 2 is a Linux program that Windows does not run
// itself: the copy in the distribution gets its execute bit, and the
// supervisor checks that it is a Linux program at each launch.
func runnable(goos string, info os.FileInfo, name string, inWSL bool) bool {
	if inWSL {
		return true
	}
	if goos == "windows" {
		return strings.EqualFold(path.Ext(name), ".exe")
	}
	return info.Mode()&0100 != 0
}

// refused is ErrPackage with the check that failed and, when there is one, the
// error behind it. Callers still match ErrPackage, and the API still answers
// with its fixed text; the detail is for the log of the owner, which before
// showed the same "invalid or unverified addon package" for every check.
func refused(check string, cause error) error {
	if cause == nil {
		return fmt.Errorf("%w: %s", ErrPackage, check)
	}
	// %v and not %w: the cause names the check for a person, and must not
	// change how a caller classifies the failure (a wrapped context error
	// would read as a cancellation).
	return fmt.Errorf("%w: %s: %v", ErrPackage, check, cause)
}
