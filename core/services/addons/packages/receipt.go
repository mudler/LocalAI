// SPDX-License-Identifier: MIT
package packages

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// PublisherVerification is scoped provenance, not public trust or deployment eligibility.
const PublisherVerification = "sha256+sigstore-publisher"

const ManualVerification = "sha256+publisher-unverified"
const MissingTransparency = "missing_transparency_entry"
const UnknownAuthority = "unknown_authority"

// ManualApproval is recorded in both the package receipt and operation journal.
// A session credential or review handle never belongs here.
type ManualApproval struct {
	Origin          string   `json:"origin"`
	Digest          string   `json:"digest"`
	AddonID         string   `json:"addonId"`
	Version         string   `json:"version"`
	By              string   `json:"by"`
	At              string   `json:"at"`
	Reason          string   `json:"reason"`
	Operations      []string `json:"operations"`
	CredentialHosts []string `json:"credentialHosts"`
}

// PackageIcon records the verified icon of a package. The digest is of the
// packaged bytes, so a host that serves the icon can pin what it serves.
type PackageIcon struct {
	Path      string `json:"path"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	MediaType string `json:"mediaType"`
}

type PackageReceipt struct {
	// PublisherFilePolicy binds the additional bundle/deployment signer pin. Policy
	// holds the configured source policy, or the bundle pin for an unknown source.
	PublisherFilePolicy string `json:"publisherFilePolicy,omitempty"`
	// NewPublisherLibrary distinguishes a detached file introducing a library from a removed source.
	NewPublisherLibrary bool `json:"newPublisherLibrary,omitempty"`
	// IndexPublisher authenticates the catalog index, not the package digest.
	IndexPublisher *cosignverify.PublisherMatch `json:"indexPublisher,omitempty"`
	Publisher      *cosignverify.PublisherMatch `json:"publisher,omitempty"`
	ManualApproval *ManualApproval              `json:"manualApproval,omitempty"`
	Digest         string                       `json:"digest"`
	SourceID       string                       `json:"sourceId"`
	SourceURL      string                       `json:"sourceUrl"`
	Channel        string                       `json:"channel,omitempty"`
	Selection      string                       `json:"selection"`
	Reference      string                       `json:"reference"`
	Verification   string                       `json:"verification"`
	// Signer is the identity the package was verified against, recorded only
	// when the verification was a signature check and the source is not the
	// official library. When the library names the signer by a pattern, it is
	// the pinned source repository (see catalog.VerificationPolicy.SignerLabel).
	// It lets the UI say who signed an add-on LocalAI did not review.
	Signer string `json:"signer,omitempty"`
	// Policy is the signer requirement the signature passed.
	Policy *catalog.VerificationPolicy `json:"policy,omitempty"`
	// Origin says in words where an unlisted package came from. It is set
	// for a package installed from a local file ("local file, unsigned") and
	// empty for a library package, whose source and verification say it all.
	Origin    string            `json:"origin,omitempty"`
	Manifest  contract.Manifest `json:"manifest"`
	Directory string            `json:"directory"`
	// Icon is set only when the manifest declares one and the package holds a
	// valid immutable file of the declared type.
	Icon *PackageIcon `json:"icon,omitempty"`
	// Glyph is the verified glyph, under the same rule as Icon, restricted to
	// image types with alpha.
	Glyph *PackageIcon `json:"glyph,omitempty"`
	// Skills lists the files of each skill the manifest declares, with their
	// digests, so the copy into the chats' skill layer checks them again.
	Skills []PackageSkill `json:"skills,omitempty"`
}

// StagedPackage is an opaque, single-use capability bound to the creating installer.
type StagedPackage struct{ state *stagedState }
type stagedState struct {
	mu           sync.Mutex
	owner        *Installer
	dir          string
	receipt      PackageReceipt
	manualReason string
	used         bool
	// unknownSource is set by StageSigned. See UnknownSource.
	unknownSource bool
	// library is set by StageSigned. See Library.
	library catalog.Source
}

// ManualReason is the host diagnosis for this stage; empty for ordinary files.
func (s StagedPackage) ManualReason() string {
	if s.state == nil {
		return ""
	}
	return s.state.manualReason
}

// UnknownSource reports whether the package came from a signed bundle that
// names a library this host did not have when it staged it. Only the signer
// then ties it to an earlier install: see recovery.CheckSigner.
func (s StagedPackage) UnknownSource() bool {
	return s.state != nil && s.state.unknownSource
}

// Library is the library a signed bundle names, held to the signer the
// signature passed. Only the signer is proven: the signature does not cover the
// ID or the address, which the host vouches for only when UnknownSource is
// false. The zero value for any other stage.
func (s StagedPackage) Library() catalog.Source {
	if s.state == nil {
		return catalog.Source{}
	}
	return s.state.library
}

// Receipt returns what the staged package has verified so far: its digest,
// the trusted source and channel it was resolved from, its verification level
// and its manifest. The directory is empty until the package is committed. A
// staged package that was not made by an installer has the zero receipt.
func (s StagedPackage) Receipt() PackageReceipt {
	if s.state == nil {
		return PackageReceipt{}
	}
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	r := s.state.receipt
	if r.Publisher != nil {
		match := *r.Publisher
		r.Publisher = &match
	}
	if r.IndexPublisher != nil {
		match := *r.IndexPublisher
		r.IndexPublisher = &match
	}
	return r
}

// EncodeReceipt returns the bytes of receipt.json for r and the receipt that
// those bytes decode to. The two receipts can differ: an empty list or map of
// the manifest is left out of the JSON and decodes to nil.
func EncodeReceipt(r PackageReceipt) ([]byte, PackageReceipt, error) {
	b, e := json.Marshal(r)
	if e != nil {
		return nil, PackageReceipt{}, e
	}
	var out PackageReceipt
	if e = json.Unmarshal(b, &out); e != nil {
		return nil, PackageReceipt{}, e
	}
	return b, out, nil
}

func (i *Installer) Commit(ctx context.Context, s StagedPackage) (PackageReceipt, error) {
	r, release, err := i.CommitForPublication(ctx, s)
	if release != nil {
		release()
	}
	return r, err
}

// CommitForPublication transfers the publisher lease to the owner on success.
// Keep it through the generation journal and candidate start, not just rename.
// Public packages return a nil release. Failure leaves no lease with the caller.
func (i *Installer) CommitForPublication(ctx context.Context, s StagedPackage) (PackageReceipt, func(), error) {
	release, err := i.HoldPublisher(ctx, s.Receipt())
	if err != nil {
		return PackageReceipt{}, nil, err
	}
	r, err := i.commit(ctx, s, nil)
	if err != nil && release != nil {
		release()
		release = nil
	}
	return r, release, err
}

var ErrPublisherPolicy = errors.New("publisher policy changed; review again")

// RequiresPublisherLease includes public packages selected by a private index.
func (r PackageReceipt) RequiresPublisherLease() bool {
	return r.IndexPublisher != nil || r.Publisher != nil || r.Verification == PublisherVerification
}

// HoldPublisher reacquires authority for an unpublished generation on resume.
func (i *Installer) HoldPublisher(ctx context.Context, r PackageReceipt) (func(), error) {
	if !r.RequiresPublisherLease() {
		return nil, nil
	}
	if (r.Publisher != nil) != (r.Verification == PublisherVerification) || (r.Publisher != nil && r.Publisher.Digest != r.Digest) || i.AcquirePublisher == nil {
		return nil, fmt.Errorf("%w: policy unavailable", ErrPublisherPolicy)
	}
	// Both matches are owner-verified against one global policy revision. A
	// lease on either match freezes that snapshot; never take a nested reader.
	dependency := r.Publisher
	if idx := r.IndexPublisher; idx != nil {
		if idx.Revision == 0 || (dependency != nil && dependency.Revision != idx.Revision) {
			return nil, ErrPublisherPolicy
		}
		dependency = idx
	}
	release, err := i.AcquirePublisher(ctx, *dependency)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPublisherPolicy, err)
	}
	if release == nil {
		return nil, fmt.Errorf("%w: policy unavailable", ErrPublisherPolicy)
	}
	return release, nil
}

// CommitManual publishes only a freshly staged manual file with the exact
// approval recorded by the owner after its authorization and grant checks.
func (i *Installer) CommitManual(ctx context.Context, s StagedPackage, a ManualApproval) (PackageReceipt, error) {
	receipt, err := i.commit(ctx, s, &a)
	if err != nil && s.state != nil && s.state.owner == i && s.Receipt().Verification == ManualVerification {
		if clean := i.Discard(s); clean != nil && !errors.Is(clean, ErrPackage) {
			err = errors.Join(err, clean)
		}
	}
	return receipt, err
}

func (i *Installer) commit(ctx context.Context, s StagedPackage, a *ManualApproval) (PackageReceipt, error) {
	if s.state == nil {
		return PackageReceipt{}, ErrPackage
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.owner != i || st.used {
		return PackageReceipt{}, ErrPackage
	}
	if e := ctx.Err(); e != nil {
		return PackageReceipt{}, e
	}
	// The random basename is reserved by Stage in this private root; renaming never
	// targets an existing version or deletes a previously published package.
	dest := filepath.Join(filepath.Dir(st.dir), "package-"+filepath.Base(st.dir))
	if _, e := os.Lstat(dest); !os.IsNotExist(e) {
		return PackageReceipt{}, ErrPackage
	}
	receipt := st.receipt
	if (receipt.Verification == ManualVerification) != (a != nil) {
		return PackageReceipt{}, ErrPackage
	}
	if a != nil {
		if a.By == "" || a.At == "" || a.Digest != receipt.Digest || a.Reason == "" || a.Reason != st.manualReason || a.AddonID != receipt.Manifest.ID || a.Version != receipt.Manifest.Version {
			return PackageReceipt{}, ErrPackage
		}
		receipt.ManualApproval = a
	}
	receipt.Directory = dest
	// The caller journals the receipt and the supervisor compares it with
	// receipt.json before a launch, so return the receipt as it is on disk.
	b, receipt, e := EncodeReceipt(receipt)
	if e != nil {
		return PackageReceipt{}, e
	}
	if e = os.WriteFile(filepath.Join(st.dir, "receipt.json"), b, 0400); e != nil {
		return PackageReceipt{}, e
	}
	e = filepath.Walk(st.dir, func(p string, info os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		mode := os.FileMode(0400)
		if info.IsDir() || info.Mode()&0111 != 0 {
			mode = 0500
		}
		return os.Chmod(p, mode) // #nosec G122 -- the tree is owned by this process and locked; the walk only normalises its own files
	})
	if e != nil {
		return PackageReceipt{}, e
	}
	if e = ctx.Err(); e != nil {
		return PackageReceipt{}, e
	}
	if e = os.Rename(st.dir, dest); e != nil {
		return PackageReceipt{}, e
	}
	st.used = true
	return receipt, nil
}

// Discard consumes an unpublished stage without publishing an installed receipt.
// Only its creating installer can remove it; installed packages are untouched.
func (i *Installer) Discard(s StagedPackage) error {
	if s.state == nil {
		return ErrPackage
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.owner != i || st.used {
		return ErrPackage
	}
	// Commit may already have sealed some directories before failing. Open
	// the private tree as a root; never chmod a target outside that root.
	if st.receipt.Verification == ManualVerification {
		root, e := os.OpenRoot(st.dir)
		if e != nil {
			return e
		}
		e = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return root.Chmod(path, 0700)
			}
			return nil
		})
		ce := root.Close()
		if e != nil || ce != nil {
			return errors.Join(e, ce)
		}
	}
	if e := os.RemoveAll(st.dir); e != nil {
		return e
	}
	st.used = true
	return nil
}

// PlainUpload reports a package from an uploaded file that nothing signs. A
// signed file, and a manual approval of one whose publisher could not be
// verified, are not plain uploads: they name an author.
func (r PackageReceipt) PlainUpload() bool {
	return r.SourceID == zipformat.SourceID && r.Verification == zipformat.Verification && r.Publisher == nil &&
		r.IndexPublisher == nil && r.ManualApproval == nil && r.Policy == nil && r.Signer == ""
}

// Signed reports a package whose signature was verified, by public trust or by
// an enrolled publisher.
func (r PackageReceipt) Signed() bool {
	return r.Verification == "sha256+sigstore" || r.ScopedPublisher()
}

// VerifiedLibrary reports a signed package of a library entry: the signature
// passed the policy of the library. A scoped publisher receipt counts only
// when it is complete.
func (r PackageReceipt) VerifiedLibrary() bool {
	if r.SourceID == "" || r.SourceID == zipformat.SourceID || r.Policy == nil || !r.Policy.RequireSignature {
		return false
	}
	return (r.Verification == "sha256+sigstore" && r.Publisher == nil) || r.PublisherPrincipal() != ""
}

// ScopedPublisher includes incomplete receipts so that missing fields cannot
// silently turn the continuity check into the legacy public/unsigned path.
func (r PackageReceipt) ScopedPublisher() bool {
	return r.Publisher != nil || r.Verification == PublisherVerification
}

// PublisherPrincipal is stable across releases, signatures and unrelated policy
// revisions. It is empty for incomplete or non-publisher receipts. Never use
// this as a verification verdict: the candidate still needs a current match.
func (r PackageReceipt) PublisherPrincipal() string {
	p := r.Publisher
	if r.Verification != PublisherVerification || p == nil || p.ProfileID == "" || p.Issuer == "" || p.Identity == "" || p.Repository == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q %q %q %q", p.ProfileID, p.Issuer, p.Identity, p.Repository))))
}

// SamePublisher compares only publisher continuity. Public and unsigned
// packages remain subject to their existing identity and source checks.
func (r PackageReceipt) SamePublisher(next PackageReceipt) bool {
	if !r.ScopedPublisher() && !next.ScopedPublisher() {
		return true
	}
	key := r.PublisherPrincipal()
	return key != "" && key == next.PublisherPrincipal()
}

// SameSigner reports whether next is held to the signer of r: the same label
// and, when both record it, the same policy. The label alone does not tell a
// pattern or another issuer apart. A receipt written without the policy has
// only the label.
func (r PackageReceipt) SameSigner(next PackageReceipt) bool {
	if !r.SamePublisher(next) {
		return false
	}
	if r.Signer != next.Signer {
		return false
	}
	a, b := r.Policy, next.Policy
	return a == nil || b == nil || (a.Issuer == b.Issuer && a.Identity == b.Identity &&
		a.IdentityRegex == b.IdentityRegex && a.SourceRepository == b.SourceRepository)
}

// officialSigner reports whether r came from the official library and its
// verified signature is the one of the shipped packaging workflow. The library
// ID and address alone are not enough: an administrator sets the signer of a
// library.
func (r PackageReceipt) officialSigner() bool {
	p := r.Policy
	return catalog.IsOfficialPackage(r.SourceID, r.SourceURL, r.Verification) && p != nil && p.RequireSignature &&
		p.Issuer == catalog.OfficialLibrary().Policy.Issuer && p.IdentityRegex == "" && p.SourceRepository == "" &&
		catalog.IsOfficialSigner(p.Identity)
}

// SameOfficialLibrary reports whether r and next are packages of the official
// library, although its address and signer may name different LocalAI releases.
// next must carry the official signature. Releases before 5.2.0 did not record
// the signer in the receipt, so an installed package of the official library
// without one is accepted as r.
func (r PackageReceipt) SameOfficialLibrary(next PackageReceipt) bool {
	if !next.officialSigner() {
		return false
	}
	if r.Policy == nil {
		return catalog.IsOfficialPackage(r.SourceID, r.SourceURL, r.Verification)
	}
	return r.officialSigner()
}

// LibraryIdentity names the library and signer a privileged host grant is bound
// to. The preinstall file and a receipt go through it, so there is one notion
// to compare. It is empty, and so matches nothing, without an exact issuer and
// signer identity.
func LibraryIdentity(sourceID, sourceURL, channel, issuer, identity string) string {
	if sourceID == "" || sourceURL == "" || issuer == "" || identity == "" {
		return ""
	}
	// The address of the official library names the LocalAI release, so an
	// install made before an upgrade of LocalAI records an older one.
	if catalog.IsOfficialSource(sourceID, sourceURL) {
		sourceURL = ""
	}
	return fmt.Sprintf("%q %q %q %q %q", sourceID, sourceURL, channel, issuer, identity)
}

// PolicyLibraryIdentity binds a deployment rule to the entire verified signer
// policy, not its display label. Preserve the existing exact-identity key.
func PolicyLibraryIdentity(sourceID, sourceURL, channel string, p catalog.VerificationPolicy) string {
	if sourceID == "" || sourceURL == "" || !p.RequireSignature || p.Check() != nil || !p.ValidForAddon() {
		return ""
	}
	if p.SourceRepository == "" {
		return LibraryIdentity(sourceID, sourceURL, channel, p.Issuer, p.Identity)
	}
	if catalog.IsOfficialSource(sourceID, sourceURL) {
		sourceURL = ""
	}
	return fmt.Sprintf("pinned %q %q %q %q %q %q %q", sourceID, sourceURL, channel, p.Issuer, p.Identity, p.IdentityRegex, p.SourceRepository)
}

// LibraryIdentity is the LibraryIdentity of an installed or staged package. The
// signer label is not used: it drops the issuer, and for a pattern policy it
// names a repository and no one signer.
func (r PackageReceipt) LibraryIdentity() string {
	p := r.Policy
	if r.Verification != "sha256+sigstore" || p == nil {
		return ""
	}
	return PolicyLibraryIdentity(r.SourceID, r.SourceURL, r.Channel, *p)
}

// HostPackage is what privileged grants know of this package.
func (r PackageReceipt) HostPackage() hostops.Package {
	return hostops.Package{Library: r.LibraryIdentity(), Key: r.GrantKey(), CredentialHosts: strings.Join(r.Manifest.Capabilities.CredentialHosts, " ")}
}

// GrantKey names what an administrator approves when they grant a privileged
// operation. A signed package is its library and the whole policy it was
// verified against, so a later release keeps the grant and another signer does
// not get it. An unsigned package has no author to name, so it is its digest
// and every new file needs a new approval. Empty matches nothing.
func (r PackageReceipt) GrantKey() string {
	if r.Publisher != nil {
		return fmt.Sprintf("publisher:%x", sha256.Sum256([]byte(fmt.Sprintf("%q %d %q %q %q %q", r.Publisher.ProfileID, r.Publisher.Revision, r.Publisher.Repository, r.Digest, r.SourceID, r.SourceURL))))
	}
	if r.Verification != "sha256+sigstore" {
		if r.Digest == "" {
			return ""
		}
		return "digest:" + r.Digest
	}
	p := r.Policy
	if p == nil || !p.RequireSignature {
		return ""
	}
	name := fmt.Sprintf("%q %q %q %q %q %q", r.SourceID, r.SourceURL, p.Issuer, p.Identity, p.IdentityRegex, p.SourceRepository)
	// The address and the signer of the official library name the LocalAI
	// release, which must not take the grants away.
	if catalog.IsOfficialSource(r.SourceID, r.SourceURL) && p.IdentityRegex == "" && p.SourceRepository == "" && catalog.IsOfficialSigner(p.Identity) {
		name = fmt.Sprintf("official %q", p.Issuer)
	}
	return fmt.Sprintf("signer:%x", sha256.Sum256([]byte(name)))
}
