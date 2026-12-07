// SPDX-License-Identifier: MIT
package packages

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// signedBundle is a bundle whose signature passed.
type signedBundle struct {
	*bundle.Bundle
	// label is the signer the package was verified against.
	label string
	// held is the policy label comes from, which the receipt records.
	held          catalog.VerificationPolicy
	unknownSource bool
	manualReason  string
	publisher     *cosignverify.PublisherMatch
	// verified is the signer requirement the bundle itself states and passed.
	verified catalog.VerificationPolicy
}

// openSigned opens a bundle and verifies its signature over the signed digest.
// Nothing signs the descriptor, so nothing in it may lower what is required:
// it can only name things that are then checked.
//
// required, when set, is the signer the deployment demands. Nil takes the
// signer the bundle states. A library the host has under the claimed ID must
// also have the claimed address, and its own policy must pass as well. The
// official library is never accepted on the word of the bundle: the host must
// have it.
func (i *Installer) openSigned(ctx context.Context, path string, trusted root.TrustedMaterial, required *catalog.VerificationPolicy) (signedBundle, error) {
	return i.checkSigned(ctx, path, trusted, required, false)
}

func (i *Installer) checkSigned(ctx context.Context, path string, trusted root.TrustedMaterial, required *catalog.VerificationPolicy, manual bool) (signedBundle, error) {
	var reason string
	var out signedBundle
	if e := ctx.Err(); e != nil {
		return out, e
	}
	b, e := bundle.Open(path, i.byteLimit(), i.fileLimit())
	if e != nil {
		// %w keeps the code of the bundle error for the caller.
		return out, fmt.Errorf("%w: %w", ErrPackage, e)
	}
	d := b.Descriptor()
	claim := d.Library
	if !catalog.ValidSourceID(claim.ID) || claim.ID == zipformat.SourceID {
		return out, refused("the bundle names no usable library ID", nil)
	}
	if d.OS != i.Host.OS || d.Arch != i.Host.Arch {
		return out, fileErr(FileWrongPlatform, "The signed bundle is for another platform than this host")
	}

	var first catalog.VerificationPolicy
	if required != nil {
		first = *required
	} else {
		first = catalog.VerificationPolicy{Issuer: claim.Issuer, Identity: claim.Identity, IdentityRegex: claim.IdentityRegex, SourceRepository: claim.SourceRepository}
	}
	// A bundle is always verified, so the requirement is not a choice here.
	first.RequireSignature = true
	policies := []catalog.VerificationPolicy{first}

	var source catalog.Source
	known := false
	if i.Catalog.Sources != nil {
		source, known = i.Catalog.Sources.Configured(claim.ID)
	}
	// A library of backends or models was never trusted to name add-on signers.
	if known && source.Kind != "" && source.Kind != catalog.KindAddon {
		return out, refused("the bundle names a library of this host that is not an add-on library", nil)
	}
	if known && source.URL != claim.URL {
		return out, refused("the bundle names a library of this host with another address", nil)
	}
	if (claim.ID == catalog.OfficialLibraryID || catalog.IsOfficialAddonURL(claim.URL)) &&
		(!known || !catalog.IsOfficialSource(source.ID, source.URL)) {
		return out, refused("the bundle claims the official library, which this host does not have", nil)
	}
	if known {
		policies = append(policies, source.Policy)
	}

	digest := b.Layout().Root().Digest
	pins := make([]cosignverify.Policy, 0, len(policies))
	for _, p := range policies {
		if !p.RequireSignature || p.Check() != nil || !p.ValidForAddon() {
			return out, refused("there is no valid add-on signer policy", p.Check())
		}
		pins = append(pins, p.CosignPolicy())
	}
	var publisher *cosignverify.PublisherMatch
	for _, pin := range pins {
		var verifier *cosignverify.Verifier
		material := trusted
		if material == nil {
			material = i.SignatureTrust
		}
		if material != nil {
			verifier, e = cosignverify.NewVerifierWithTrustedMaterial(pin, nil, nil, material)
		} else {
			verifier, e = cosignverify.NewVerifier(pin, nil, nil)
		}
		if e == nil {
			if manual {
				e = verifier.VerifyManualFileDigest(digest, b.Signature())
				if errors.Is(e, cosignverify.ErrMissingTransparency) {
					reason = MissingTransparency
					continue
				}
				// Unauthenticated identity claims cannot satisfy a configured library pin.
				if errors.Is(e, cosignverify.ErrUnknownAuthority) && !known && required == nil {
					reason = UnknownAuthority
					continue
				}
			} else {
				e = verifier.VerifyDigest(digest, b.Signature())
			}
		}
		if e != nil {
			// An explicit trust root is exclusive, notably for deployment seeds.
			if trusted != nil || manual || i.Publishers == nil {
				return out, refused("signature check", e)
			}
			// No combining successes across trust paths: one private record must
			// satisfy every policy, including pins already tried on the public path.
			publisher, e = i.checkPublisher(ctx, "local-file", digest.String(), func(lookup cosignverify.PublisherLookup) (*cosignverify.PublisherMatch, error) {
				return b.VerifyPublisher(ctx, lookup, pins...)
			})
			if e != nil {
				return out, e
			}
			break
		}
	}
	if manual {
		if reason == "" {
			return out, ErrPackage
		} // verified files use StageSigned
		if i.Catalog.Sources == nil || i.Catalog.Sources.Removed(claim.ID) || (!known && i.Catalog.Sources.URLInUse(claim.URL)) {
			return out, ErrPackage
		}
		if !known && catalog.CheckAddonSource(catalog.Source{ID: claim.ID, Name: claim.ID, URL: claim.URL, Enabled: true, Policy: first}) != nil {
			return out, ErrPackage
		}
		return signedBundle{Bundle: b, manualReason: reason}, nil
	}
	// The label of the library's own policy, when there is one, so that the
	// receipt equals the one of an install from that library.
	return signedBundle{Bundle: b, publisher: publisher, label: policies[len(policies)-1].SignerLabel(), held: policies[len(policies)-1], unknownSource: !known, verified: first}, nil
}

// InspectSigned verifies a signed bundle as StageSigned does, without
// extracting it. The signer is the identity the signature was checked against.
// The descriptor is what the file claims: only its digest and what openSigned
// checks are proven, and the package manifest has not been read.
func (i *Installer) InspectSigned(ctx context.Context, path string, trusted root.TrustedMaterial, required *catalog.VerificationPolicy) (bundle.Descriptor, string, error) {
	b, e := i.openSigned(ctx, path, trusted, required)
	if e != nil {
		return bundle.Descriptor{}, "", e
	}
	return b.Descriptor(), b.label, nil
}

// StageSigned stages the package of a signed bundle, with the receipt that an
// install from its library records. Nil trusted uses SignatureTrust, or the
// public Sigstore trust. For required see openSigned.
//
// When the result has UnknownSource, a caller that replaces an installed
// add-on or reuses its data must also call recovery.CheckSigner.
func (i *Installer) StageSigned(ctx context.Context, path string, trusted root.TrustedMaterial, required *catalog.VerificationPolicy, progress func(Progress)) (out StagedPackage, err error) {
	report := func(Progress) {}
	if progress != nil {
		report = progress
	}
	report(Progress{Phase: "verifying"})
	b, e := i.openSigned(ctx, path, trusted, required)
	if e != nil {
		return out, e
	}
	return i.extractBundle(ctx, b, report, "")
}

// StageManualReview hashes and verifies the same private snapshot. Its stage
// cannot be published with Commit. No library identity is carried forward.
func (i *Installer) StageManualReview(ctx context.Context, path, expected string) (StagedPackage, error) {
	var none StagedPackage
	_, dir, e := i.newStageDir()
	if e != nil {
		return none, e
	}
	defer os.RemoveAll(dir)
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > i.byteLimit() {
		return none, ErrPackage
	}
	f, e := os.Open(path)
	if e != nil {
		return none, e
	}
	defer f.Close()
	snapshot := filepath.Join(dir, "upload.zip")
	dst, e := os.OpenFile(snapshot, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return none, e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(dst, h), io.LimitReader(contextReader{ctx, f}, i.byteLimit()+1))
	ce := dst.Close()
	if e != nil {
		return none, e
	}
	if ce != nil {
		return none, ce
	}
	if n > i.byteLimit() || fmt.Sprintf("sha256:%x", h.Sum(nil)) != expected {
		return none, ErrPackage
	}
	b, e := i.checkSigned(ctx, snapshot, nil, nil, true)
	if e != nil {
		return none, e
	}
	return i.extractBundle(ctx, b, func(Progress) {}, expected)
}

func (i *Installer) extractBundle(ctx context.Context, b signedBundle, report func(Progress), manualDigest string) (out StagedPackage, err error) {
	d := b.Descriptor()
	img, e := b.Layout().Image()
	if e != nil {
		return out, refused("reading the image of the bundle", e)
	}
	_, dir, e := i.newStageDir()
	if e != nil {
		return out, e
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	size, e := i.extractImage(ctx, img, dir, report)
	if e != nil {
		if ce := ctx.Err(); ce != nil {
			return out, ce
		}
		return out, fmt.Errorf("%w: unpacking the bundle: %w", ErrPackage, e)
	}
	m, images, skillFiles, e := i.inspectStage(dir, manualDigest == "")
	if e != nil {
		return out, fmt.Errorf("%w: checking the package of the bundle: %w", ErrPackage, e)
	}
	// The version is the manifest's. The descriptor repeats the label of the
	// library entry, which for a development build is not the build's version.
	if m.ID != d.AddonID || m.OS != d.OS || m.Arch != d.Arch {
		return out, refused(fmt.Sprintf("the package is %s for %s/%s, the bundle names %s for %s/%s", m.ID, m.OS, m.Arch, d.AddonID, d.OS, d.Arch), nil)
	}
	if _, e = os.Lstat(filepath.Join(dir, "receipt.json")); !os.IsNotExist(e) {
		return out, refused("the package carries a receipt.json", nil)
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	if manualDigest != "" {
		return StagedPackage{&stagedState{owner: i, dir: dir, manualReason: b.manualReason, receipt: PackageReceipt{Digest: manualDigest, SourceID: zipformat.SourceID, Selection: m.Version, Verification: ManualVerification, Origin: "manual one-file approval, publisher unverified", Manifest: m, Icon: images.icon, Glyph: images.glyph, Skills: skillFiles}}}, nil
	}
	report(Progress{Phase: "verified", Bytes: size})
	// The update check resolves the selection in the library, so it must not be
	// a string that only the unsigned descriptor states.
	selection := d.Library.Channel
	if selection == "" {
		selection = m.Version
	}
	signer := b.label
	verification := "sha256+sigstore"
	if b.publisher != nil {
		verification = PublisherVerification
	} else if catalog.IsOfficialSource(d.Library.ID, d.Library.URL) {
		signer = ""
	}
	var filePolicy string
	if b.publisher != nil {
		pins, _ := json.Marshal(struct {
			Bundle        catalog.VerificationPolicy
			UnknownSource bool
		}{b.verified, b.unknownSource})
		filePolicy = fmt.Sprintf("%x", sha256.Sum256(pins))
	}
	library := catalog.Source{ID: d.Library.ID, Name: d.Library.ID, URL: d.Library.URL, Enabled: true, Policy: b.verified}
	return StagedPackage{&stagedState{owner: i, dir: dir, unknownSource: b.unknownSource, library: library, receipt: PackageReceipt{
		NewPublisherLibrary: b.publisher != nil && b.unknownSource, PublisherFilePolicy: filePolicy, Publisher: b.publisher, Digest: d.Digest, SourceID: d.Library.ID, SourceURL: d.Library.URL, Channel: d.Library.Channel, Selection: selection,
		Reference: d.Reference, Verification: verification, Signer: signer, Policy: &b.held, Manifest: m, Icon: images.icon, Glyph: images.glyph, Skills: skillFiles}}}, nil
}
