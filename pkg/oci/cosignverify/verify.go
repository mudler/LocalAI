// Package cosignverify verifies cosign-signed OCI images using sigstore-go.
//
// LocalAI uses this to gate backend installs on a keyless-cosign signature
// from a trusted GitHub Actions OIDC identity, so a registry/tag compromise
// alone is not sufficient to ship a tampered backend image.
//
// Producer side: CI signs each pushed backend image with cosign 2.2+ and
// the `--new-bundle-format --registry-referrers-mode=oci-1-1` flags. The
// signature is then a standalone Sigstore bundle stored as an OCI 1.1
// referrer of the image manifest.
//
// Consumer side (this package): bundle.go discovers the bundle via the
// referrers API and hands it directly to sigstore-go's verifier. There is
// no legacy-cosign-annotation fallback — we own both ends.
package cosignverify

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	registrytypes "github.com/docker/docker/api/types/registry"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/xlog"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// ErrPolicyRejected marks a verification that reached a decision: the image
// carries no signature, or its signature does not satisfy the policy.
//
// Callers need the distinction because every other failure here (the TUF
// root or the registry being unreachable, a timeout, a 5xx) says nothing
// about the image, and a caller that keeps a copy verified earlier may serve
// it through an outage but must never serve it over a refusal.
var ErrPolicyRejected = errors.New("rejected by the signature policy")

// Policy is the verification policy a backend image must satisfy.
//
// At least one of Issuer / IssuerRegex must be set, and at least one of
// Identity / IdentityRegex. The (Issuer, Identity) pair pins which OIDC
// principal Fulcio issued the signing cert to — for GitHub Actions keyless
// signing this is typically:
//
//	Issuer:        "https://token.actions.githubusercontent.com"
//	IdentityRegex: "^https://github.com/<org>/<repo>/\\.github/workflows/<file>@refs/.*"
//
// A registry compromise alone cannot satisfy this; the attacker would also
// need to compromise the GitHub Actions OIDC identity to obtain a Fulcio
// cert with a matching SAN.
type Policy struct {
	Issuer        string
	IssuerRegex   string
	Identity      string
	IdentityRegex string

	// SourceRepository, when set, must equal the signing certificate's
	// source-repository extension exactly (for GitHub Actions,
	// https://github.com/<owner>/<repo>). When a reusable signing
	// workflow is shared by several repositories, the SAN names that
	// shared workflow, so the SAN alone accepts a signature made for any
	// of its callers; the source repository is what pins the caller.
	SourceRepository string

	// TUFRootURL overrides the default sigstore public-good TUF mirror
	// (tuf-repo-cdn.sigstore.dev). Leave empty for the public good.
	TUFRootURL string

	// TUFCachePath overrides the on-disk cache directory for the TUF
	// metadata. Leave empty for the process default (SetDefaultTUFCachePath),
	// or the sigstore-go default ($HOME/.sigstore) when that is not set.
	TUFCachePath string

	// RequireTLog requires an inclusion proof from the Rekor transparency
	// log. Defaults to true; only disable for testing.
	RequireTLog *bool

	// RequireSCT requires the signing certificate to embed a Signed
	// Certificate Timestamp from the certificate-transparency log.
	// Defaults to true.
	RequireSCT *bool

	// NotBefore rejects signatures whose Rekor integrated time is older
	// than this. This is the revocation lever: keyless cosign certs are
	// ephemeral so there is no CA-side revocation, but advancing NotBefore
	// in the gallery YAML invalidates any signature produced before a
	// known compromise window. Zero value means no time-based cutoff.
	NotBefore time.Time
}

func boolOrTrue(b *bool) bool {
	if b == nil {
		return true
	}
	return *b
}

// Validate returns an error if the policy is missing required fields.
func (p Policy) Validate() error {
	if p.Issuer == "" && p.IssuerRegex == "" {
		return errors.New("cosignverify: policy must set Issuer or IssuerRegex")
	}
	if p.Identity == "" && p.IdentityRegex == "" {
		return errors.New("cosignverify: policy must set Identity or IdentityRegex")
	}
	if p.SourceRepository != "" {
		return CheckSourceRepository(p.SourceRepository)
	}
	return nil
}

// CheckSourceRepository applies the rule of Policy.SourceRepository to one
// value, so a caller that stores a policy refuses what the verifier would
// refuse later.
func CheckSourceRepository(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.TrimSpace(s) != s {
		return errors.New("cosignverify: source repository must be an https URL, such as https://github.com/<owner>/<repo>")
	}
	return nil
}

// certificateIdentity is the identity a signature's certificate must match.
// Without a source repository it is exactly the short identity used before
// the field existed.
func (p Policy) certificateIdentity() (verify.CertificateIdentity, error) {
	if p.SourceRepository == "" {
		return verify.NewShortCertificateIdentity(p.Issuer, p.IssuerRegex, p.Identity, p.IdentityRegex)
	}
	san, err := verify.NewSANMatcher(p.Identity, p.IdentityRegex)
	if err != nil {
		return verify.CertificateIdentity{}, err
	}
	issuer, err := verify.NewIssuerMatcher(p.Issuer, p.IssuerRegex)
	if err != nil {
		return verify.CertificateIdentity{}, err
	}
	return verify.NewCertificateIdentity(san, issuer, certificate.Extensions{SourceRepositoryURI: p.SourceRepository})
}

// Verifier verifies cosign-signed OCI images against a fixed Policy.
//
// Cheap to construct, safe for concurrent use. The TUF trusted root is
// fetched once per (root URL, cache path) tuple across all Verifiers in
// the process — installing N backends from the same gallery does one TUF
// fetch, not N.
type Verifier struct {
	policy  Policy
	trusted root.TrustedMaterial

	// Registry plumbing — reused from the existing pkg/oci surface so we
	// honor the same auth / transport conventions.
	auth      *registrytypes.AuthConfig
	transport http.RoundTripper
}

// NewVerifier constructs a Verifier. The trusted root is not fetched yet;
// it is loaded on the first call to VerifyImage. auth and t may be nil.
func NewVerifier(p Policy, auth *registrytypes.AuthConfig, t http.RoundTripper) (*Verifier, error) {
	if err := p.Validate(); err != nil {
		// A policy that cannot be used admits nothing, so a caller must
		// treat it as a refusal and not as an outage a cached copy covers.
		return nil, fmt.Errorf("%w: %w", ErrPolicyRejected, err)
	}
	return &Verifier{policy: p, auth: auth, transport: t}, nil
}

// NewVerifierWithTrustedMaterial uses explicitly provisioned host trust instead of
// public TUF. Never pass roots supplied by a catalog, bundle, or registry. All
// identity, SCT and transparency-log requirements remain unchanged.
func NewVerifierWithTrustedMaterial(p Policy, auth *registrytypes.AuthConfig, t http.RoundTripper, trusted root.TrustedMaterial) (*Verifier, error) {
	if trusted == nil {
		return nil, fmt.Errorf("%w: missing host trust", ErrPolicyRejected)
	}
	v, err := NewVerifier(p, auth, t)
	if err != nil {
		return nil, err
	}
	v.trusted = trusted
	return v, nil
}

// trustedMaterialCacheKey identifies which TUF mirror + on-disk cache a
// Verifier wants. Two Verifiers with identical keys share trusted material.
type trustedMaterialCacheKey struct {
	URL  string
	Path string
}

// trustedMaterialEntry keeps the trusted root of one key once it loaded. A
// failure is not kept: the next verification tries again, so one network
// error at the first install does not refuse every later one until a restart.
type trustedMaterialEntry struct {
	mu       sync.Mutex
	material root.TrustedMaterialCollection
}

var trustedMaterialCache sync.Map // map[trustedMaterialCacheKey]*trustedMaterialEntry

var (
	defaultTUFCachePathMu sync.RWMutex
	defaultTUFCachePath   string
)

// SetDefaultTUFCachePath sets the TUF cache directory of every policy that
// does not set TUFCachePath. The server sets it to a folder of its data path,
// so the trust data survives a container that is recreated and does not
// depend on a writable home folder. Empty restores the sigstore-go default.
func SetDefaultTUFCachePath(path string) {
	defaultTUFCachePathMu.Lock()
	defer defaultTUFCachePathMu.Unlock()
	defaultTUFCachePath = path
}

func (v *Verifier) tufCachePath() string {
	if v.policy.TUFCachePath != "" {
		return v.policy.TUFCachePath
	}
	defaultTUFCachePathMu.RLock()
	defer defaultTUFCachePathMu.RUnlock()
	return defaultTUFCachePath
}

// dirWritable reports whether this process can create files in dir, making
// the folder first when it is missing.
func dirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// fetchTrustedRoot reads trusted_root.json through a TUF client. A test
// replaces it to run without the network.
var fetchTrustedRoot = func(opts *tuf.Options) (*root.TrustedRoot, error) {
	client, err := tuf.New(opts)
	if err != nil {
		return nil, fmt.Errorf("cosignverify: initialising TUF client: %w", err)
	}
	trustedRootJSON, err := client.GetTarget("trusted_root.json")
	if err != nil {
		return nil, fmt.Errorf("cosignverify: fetching trusted_root.json: %w", err)
	}
	tr, err := root.NewTrustedRootFromJSON(trustedRootJSON)
	if err != nil {
		return nil, fmt.Errorf("cosignverify: parsing trusted root: %w", err)
	}
	return tr, nil
}

func (v *Verifier) loadTrustedMaterial() (root.TrustedMaterialCollection, error) {
	if v.trusted != nil {
		return root.TrustedMaterialCollection{v.trusted}, nil
	}
	cachePath := v.tufCachePath()
	key := trustedMaterialCacheKey{URL: v.policy.TUFRootURL, Path: cachePath}
	val, _ := trustedMaterialCache.LoadOrStore(key, &trustedMaterialEntry{})
	entry := val.(*trustedMaterialEntry)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.material != nil {
		return entry.material, nil
	}
	opts := tuf.DefaultOptions()
	if v.policy.TUFRootURL != "" {
		opts.RepositoryBaseURL = v.policy.TUFRootURL
	}
	if cachePath != "" {
		opts.CachePath = cachePath
	}
	tr, err := fetchTrustedRoot(opts)
	if err != nil && (cachePath == "" || !dirWritable(opts.CachePath)) {
		// The default cache is $HOME/.sigstore. A process that cannot write
		// the cache folder (a container started with another user ID, a
		// read-only home or data volume) cannot create it, and every signed
		// install would fail. The cache only saves downloads: the client still
		// starts from the root embedded in sigstore-go and checks the online
		// metadata, so reading it into memory keeps the same trust. A cache
		// folder that is writable keeps its error: the cause is elsewhere.
		xlog.Warn("Sigstore trust could not use its disk cache; reading it without a cache", "cachePath", opts.CachePath, "error", err)
		noCache := *opts
		noCache.DisableLocalCache = true
		tr, err = fetchTrustedRoot(&noCache)
	}
	if err != nil {
		return nil, err
	}
	entry.material = root.TrustedMaterialCollection{tr}
	return entry.material, nil
}

// VerifyImage resolves imageRef to its manifest digest, fetches the cosign
// signature attachment (the conventional `:sha256-<hex>.sig` tag), assembles
// a Sigstore bundle from the cosign annotations, and verifies that bundle
// against the configured Policy.
//
// Returns nil on the first signature in the attachment that satisfies the
// policy. Returns an error if none do, or if any part of the fetch fails.
func (v *Verifier) VerifyImage(ctx context.Context, imageRef string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	ref, err := name.ParseReference(imageRef)
	if err != nil {
		return fmt.Errorf("cosignverify: parse image ref %q: %w", imageRef, err)
	}

	opts := v.remoteOptions(ctx)

	digest, err := resolveDigest(ref, opts)
	if err != nil {
		return err
	}

	bun, err := bundleFromOCISignature(ref, digest, opts)
	if err != nil {
		return err
	}

	// Fetch trust only after discovering a bundle. Unsigned images need no
	// external trust service to be rejected. Signature verification is unchanged.
	trusted, err := v.loadTrustedMaterial()
	if err != nil {
		return err
	}

	return v.policy.verifyBundle(trusted, digest, bun, imageRef)
}

// resolveDigest returns the manifest digest of ref. The cosign signature is
// taken over the manifest digest directly, so this is also the artifact the
// verifier binds against. A digest-pinned ref (the typical path from
// pkg/downloader) needs no registry request.
func resolveDigest(ref name.Reference, opts []remote.Option) (v1.Hash, error) {
	if d, ok := ref.(name.Digest); ok {
		h, err := v1.NewHash(d.DigestStr())
		if err != nil {
			return v1.Hash{}, fmt.Errorf("cosignverify: parsing pinned digest %q: %w", d.DigestStr(), err)
		}
		return h, nil
	}
	desc, err := remote.Head(ref, opts...)
	if err != nil {
		return v1.Hash{}, fmt.Errorf("cosignverify: resolving image descriptor: %w", err)
	}
	return desc.Digest, nil
}

// verifyBundle is the one place a signature is judged, for a bundle read from
// a registry and for one read from a file, so the two cannot drift apart.
// subject names the artifact in errors.
func (p Policy) verifyBundle(trusted root.TrustedMaterial, digest v1.Hash, bun *bundle.Bundle, subject string) error {
	verifierOpts := []verify.VerifierOption{}
	if boolOrTrue(p.RequireSCT) {
		verifierOpts = append(verifierOpts, verify.WithSignedCertificateTimestamps(1))
	}
	if boolOrTrue(p.RequireTLog) {
		verifierOpts = append(verifierOpts, verify.WithTransparencyLog(1))
		verifierOpts = append(verifierOpts, verify.WithObserverTimestamps(1))
	}

	return p.checkBundle(trusted, digest, bun, subject, verifierOpts...)
}

// checkBundle keeps identity, signed artifact and cutoff checks identical for
// normal verification and the manual file diagnostic.
func (p Policy) checkBundle(trusted root.TrustedMaterial, digest v1.Hash, bun *bundle.Bundle, subject string, verifierOpts ...verify.VerifierOption) error {
	certID, err := p.certificateIdentity()
	if err != nil {
		// A policy that cannot be built admits nothing, whatever the
		// network does, so this is a decision rather than an outage.
		return fmt.Errorf("cosignverify: building identity policy: %w: %w", ErrPolicyRejected, err)
	}

	sev, err := verify.NewVerifier(trusted, verifierOpts...)
	if err != nil {
		return fmt.Errorf("cosignverify: constructing verifier: %w", err)
	}

	artifactDigest, err := hex.DecodeString(digest.Hex)
	if err != nil {
		return fmt.Errorf("cosignverify: decoding image digest: %w", err)
	}
	artifactPolicy := verify.WithArtifactDigest(digest.Algorithm, artifactDigest)

	result, err := sev.Verify(bun, verify.NewPolicy(artifactPolicy, verify.WithCertificateIdentity(certID)))
	if err != nil {
		return fmt.Errorf("cosignverify: verification failed for %s: %w: %w", subject, ErrPolicyRejected, err)
	}

	if !p.NotBefore.IsZero() {
		if err := enforceNotBefore(result, p.NotBefore); err != nil {
			return fmt.Errorf("cosignverify: %s: %w", subject, err)
		}
	}
	return nil
}

// enforceNotBefore rejects a verification result whose earliest verified
// timestamp predates cutoff. Used as a revocation lever — see Policy.NotBefore.
func enforceNotBefore(result *verify.VerificationResult, cutoff time.Time) error {
	if result == nil || len(result.VerifiedTimestamps) == 0 {
		// Defensive: with RequireTLog=true (the default) sigstore-go will
		// have already failed verification if there was no verifiable
		// timestamp, so this branch is only reachable if a caller set
		// RequireTLog=false. Treat as a hard error: if you opted into
		// NotBefore, you implicitly opted into needing a timestamp.
		return fmt.Errorf("%w: signature has no verified timestamp; cannot enforce NotBefore", ErrPolicyRejected)
	}
	earliest := result.VerifiedTimestamps[0].Timestamp
	for _, ts := range result.VerifiedTimestamps[1:] {
		if ts.Timestamp.Before(earliest) {
			earliest = ts.Timestamp
		}
	}
	if earliest.Before(cutoff) {
		return fmt.Errorf("%w: signature integrated time %s is before NotBefore cutoff %s",
			ErrPolicyRejected, earliest.Format(time.RFC3339), cutoff.Format(time.RFC3339))
	}
	return nil
}

func (v *Verifier) remoteOptions(ctx context.Context) []remote.Option {
	t := v.transport
	if t == nil {
		t = http.DefaultTransport
	}
	// Match the retry policy used elsewhere in pkg/oci so transient
	// registry hiccups don't fail verification.
	t = transport.NewRetry(credentials.Guard(t))

	opts := []remote.Option{
		remote.WithContext(ctx),
		remote.WithTransport(t),
		remote.WithUserAgent(internal.UserAgent()),
	}
	if v.auth != nil {
		opts = append(opts, remote.WithAuth(staticAuth{auth: v.auth}))
	} else {
		opts = append(opts, remote.WithAuthFromKeychain(credentials.Keychain()))
	}
	return opts
}

// staticAuth mirrors pkg/oci's adapter so callers can pass the same
// docker auth config they use everywhere else.
type staticAuth struct {
	auth *registrytypes.AuthConfig
}

func (s staticAuth) Authorization() (*authn.AuthConfig, error) {
	if s.auth == nil {
		return nil, nil
	}
	return &authn.AuthConfig{
		Username:      s.auth.Username,
		Password:      s.auth.Password,
		Auth:          s.auth.Auth,
		IdentityToken: s.auth.IdentityToken,
		RegistryToken: s.auth.RegistryToken,
	}, nil
}
