// Sigstore-bundle discovery for cosign-signed OCI images.
//
// Cosign 2.2+ with `--new-bundle-format --registry-referrers-mode=oci-1-1`
// stores the signature as a standalone OCI artifact discoverable via the
// OCI 1.1 referrers API. The artifact payload is a Sigstore protobuf
// bundle that sigstore-go consumes natively (no manual annotation parsing).
//
// go-containerregistry's remote.Referrers transparently falls back to the
// referrers-tag scheme (`<algo>-<hex>` tag) for registries that don't yet
// implement the referrers endpoint, so the same code path covers both.
//
// We deliberately do not support the legacy `:sha256-<hex>.sig` cosign
// signature attachment with per-annotation cert/sig/Rekor fields. CI is
// expected to sign with `--new-bundle-format`; this is a fresh integration
// and LocalAI controls both the producer (CI) and the consumer (this
// binary), so there is no reason to carry the legacy path.

package cosignverify

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/sigstore/sigstore-go/pkg/bundle"
)

// sigstoreBundleMediaTypePrefix matches every published Sigstore bundle
// version (0.1, 0.2, 0.3, ...). The artifactType lives on the referrer
// descriptor in the OCI image index returned by the referrers API.
const sigstoreBundleMediaTypePrefix = "application/vnd.dev.sigstore.bundle."

// isSigstoreBundleArtifactType reports whether the given OCI artifactType
// identifies a Sigstore bundle blob.
func isSigstoreBundleArtifactType(mt string) bool {
	return strings.HasPrefix(mt, sigstoreBundleMediaTypePrefix) && strings.HasSuffix(mt, "+json")
}

// verifyReferrers reads the Sigstore bundles that the registry lists for the
// image and gives them to judge one at a time, until judge accepts one.
//
// An image can carry several signatures, for example one from before the
// signing repository was renamed and one from after. It is admitted when one
// bundle satisfies judge by itself. Nothing is carried from one bundle to the
// next, so judge must apply the complete policy to the bundle it gets.
//
// judge returns nil to accept, or an ErrPolicyRejected error to try the next
// bundle. Any other error is not about the bundle (trust or publisher records
// that cannot be loaded), so it ends the walk.
//
// When no bundle is accepted, a referrer that the registry failed to serve
// decides the result: it may be the valid signature, so the image was not
// refused.
func verifyReferrers(ref name.Reference, imageDigest v1.Hash, opts []remote.Option, judge func(*bundle.Bundle) error) error {
	digestRef := ref.Context().Digest(imageDigest.String())

	idx, err := remote.Referrers(digestRef, opts...)
	if err != nil {
		return fmt.Errorf("cosignverify: querying referrers for %s: %w", digestRef.Name(), err)
	}
	manifest, err := idx.IndexManifest()
	if err != nil {
		return fmt.Errorf("cosignverify: reading referrers index: %w", err)
	}

	if len(manifest.Manifests) == 0 {
		return fmt.Errorf("cosignverify: no referrers found for %s: %w", digestRef.Name(), ErrPolicyRejected)
	}

	// Entries that say they are bundles go first. The others are read too,
	// because saying nothing does not mean an entry is not a bundle. A
	// registry without the referrers API leaves the index to the signing
	// client, and cosign fills the entry's artifactType from the manifest's
	// config media type rather than from its artifactType, so a correctly
	// signed image arrives here looking unsigned. The manifest itself always
	// carries the truth, so ask it.
	var candidates, others []v1.Descriptor
	for _, desc := range manifest.Manifests {
		if isSigstoreBundleArtifactType(string(desc.ArtifactType)) {
			candidates = append(candidates, desc)
		} else {
			others = append(others, desc)
		}
	}
	candidates = append(candidates, others...)
	uninspected := max(len(candidates)-maxReferrersInspected, 0)
	candidates = candidates[:len(candidates)-uninspected]

	var rejections []error
	var unreadable, outage error
	noteFailure := func(err error) {
		if errors.Is(err, ErrPolicyRejected) {
			unreadable = err
		} else {
			outage = err
		}
	}
	for _, desc := range candidates {
		b, err := bundleFromReferrer(ref, desc, opts)
		if err != nil {
			noteFailure(err)
			continue
		}
		if b == nil {
			continue
		}
		err = judge(b)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, ErrPolicyRejected):
			rejections = append(rejections, err)
		default:
			return err
		}
	}

	if outage != nil {
		return fmt.Errorf("cosignverify: could not read every referrer of %s: %w", digestRef.Name(), outage)
	}
	err = joinRejections(rejections)
	if err == nil && unreadable != nil {
		err = fmt.Errorf("cosignverify: no usable Sigstore bundle referrer for %s: %w", digestRef.Name(), unreadable)
	}
	if err == nil {
		err = fmt.Errorf("cosignverify: no Sigstore bundle referrer for %s (signed with --new-bundle-format?): %w", digestRef.Name(), ErrPolicyRejected)
	}
	if uninspected > 0 {
		return fmt.Errorf("%w (%d more referrers were not inspected)", err, uninspected)
	}
	return err
}

// joinRejections reports why no signature was accepted. It keeps one error for
// each kind of refusal, so many signatures cannot make an unbounded message.
// "Publisher not recognized" says only that a signature is by somebody else, so
// it is dropped when another signature was refused for a more precise reason:
// PublisherReason must not let it hide invalid evidence from a known signer.
func joinRejections(rejections []error) error {
	var kept, unrecognized []error
	seen := map[string]bool{}
	for _, err := range rejections {
		if errors.Is(err, ErrPublisherUnrecognized) {
			unrecognized = []error{err}
			continue
		}
		if code, _ := PublisherReason(err); !seen[code] {
			seen[code] = true
			kept = append(kept, err)
		}
	}
	switch len(kept) {
	case 0:
		return errors.Join(unrecognized...)
	case 1:
		return kept[0]
	}
	return errors.Join(kept...)
}

// maxReferrersInspected bounds one walk. Each step is a manifest fetch and
// maybe a blob fetch, and the descriptors come from a registry, so an image
// with many referrers must not turn one verification into an unbounded walk.
// Entries that say they are bundles are inspected first, so other referrers
// (SBOMs, scan reports) cannot push them out. An image has a few signatures
// and attestations, so the limit is far above real use. Who can add this many
// bundle referrers can write to the repository, and can delete the signature.
const maxReferrersInspected = 64

// maxBundleBytes bounds one bundle. A real one is some kilobytes.
const maxBundleBytes = 4 << 20

// bundleFromReferrer reads one referrer. It returns a nil bundle and no error
// for a referrer that is not a Sigstore bundle. The index entry and the
// manifest's own artifactType and first layer are all checked: the layer is
// what actually holds the bundle, and a manifest can reach a registry with
// neither field copied onto the index.
func bundleFromReferrer(ref name.Reference, desc v1.Descriptor, opts []remote.Option) (*bundle.Bundle, error) {
	artRef := ref.Context().Digest(desc.Digest.String())
	img, err := remote.Image(artRef, opts...)
	if err != nil {
		return nil, fmt.Errorf("fetching referrer image %s: %w", artRef.Name(), err)
	}
	if !isSigstoreBundleArtifactType(string(desc.ArtifactType)) {
		m, err := img.Manifest()
		if err != nil {
			return nil, fmt.Errorf("reading referrer manifest %s: %w", artRef.Name(), err)
		}
		if !isSigstoreBundleArtifactType(m.ArtifactType) &&
			(len(m.Layers) == 0 || !isSigstoreBundleArtifactType(string(m.Layers[0].MediaType))) {
			return nil, nil
		}
	}
	return fetchBundle(img)
}

func fetchBundle(img v1.Image) (*bundle.Bundle, error) {
	layers, err := img.Layers()
	if err != nil {
		return nil, fmt.Errorf("reading referrer layers: %w", err)
	}
	if len(layers) == 0 {
		return nil, fmt.Errorf("referrer artifact has no layers: %w", ErrPolicyRejected)
	}

	rc, err := layers[0].Uncompressed()
	if err != nil {
		return nil, fmt.Errorf("opening referrer blob: %w", err)
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, maxBundleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading referrer blob: %w", err)
	}
	if len(data) > maxBundleBytes {
		return nil, fmt.Errorf("referrer bundle is larger than %d bytes: %w", maxBundleBytes, ErrPolicyRejected)
	}

	b := &bundle.Bundle{}
	if err := b.UnmarshalJSON(data); err != nil {
		// The registry served this referrer in full; what it holds is not
		// a signature, which is an answer about the image.
		return nil, fmt.Errorf("parsing bundle JSON: %w: %w", ErrPolicyRejected, err)
	}
	return b, nil
}
