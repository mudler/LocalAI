// SPDX-License-Identifier: MIT
package catalog

import (
	"regexp"
	"strings"

	"github.com/mudler/LocalAI/internal"
)

const (
	// OfficialLibraryID is the source ID of the official add-on library.
	OfficialLibraryID = "official"
	// OfficialLibraryURL is the YAML index of the first-party add-ons that a
	// build without a release version reads. It is kept in this repository at
	// gallery/addons/index.yaml and served from the master branch, like the
	// model gallery. Its entries are the mutable development builds.
	OfficialLibraryURL = "https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/addons/index.yaml"
	// officialReleaseURLPrefix and OfficialReleaseAsset name the index of a
	// release: the add-on package workflow attaches it to the GitHub release of
	// each v<semver> tag. Its entries are pinned by digest to the packages that
	// the run of the tag built and signed.
	officialReleaseURLPrefix = "https://github.com/mudler/LocalAI/releases/download/"
	// OfficialReleaseAsset is the file name of the add-on index of a release.
	OfficialReleaseAsset = "addons-index.yaml"
	officialSignerPrefix = "https://github.com/mudler/LocalAI/.github/workflows/addons-package.yml@"
)

// ReleaseAssetHosts are the hosts a library index or an archive download may
// be redirected to. GitHub answers a release asset URL
// (github.com/<owner>/<repo>/releases/download/<tag>/<file>) with a 302 to a
// short-lived signed URL on its object store, so the official index of a
// release cannot be read without following that hop. Only these https hosts
// are followed, and the content keeps its own trust anchor: the signature
// policy and the pinned digests of the entries. It is a variable so a test can
// add an address it serves.
var ReleaseAssetHosts = []string{
	"github.com",
	"raw.githubusercontent.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// releaseVersionRE matches the version of a tagged build: v<semver>. The
// output of git describe for a commit after a tag (v1.2.3-14-gabc1234) does not
// match, so such a build reads the development library.
var releaseVersionRE = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+(\.[0-9A-Za-z-]+)*)?$`)

// IsReleaseVersion reports whether version is the version of a tagged build
// (v<semver>), which reads the files of its own tag rather than master.
func IsReleaseVersion(version string) bool { return releaseVersionRE.MatchString(version) }

// OfficialLibrary is the library a standard install registers on its first
// start. A release build (internal.Version is a v<semver> tag) reads the index
// attached to its own release and requires the signature of the add-on package
// workflow run of that tag, so it installs the immutable packages that release
// built. Any other build reads the index on master and requires the signature
// of the run on master. A package that the named run did not build and sign is
// refused.
func OfficialLibrary() Source { return officialLibraryFor(internal.Version) }

func officialLibraryFor(version string) Source {
	url, ref := OfficialLibraryURL, "refs/heads/master"
	if releaseVersionRE.MatchString(version) {
		url, ref = officialReleaseURLPrefix+version+"/"+OfficialReleaseAsset, "refs/tags/"+version
	}
	return Source{
		ID:      OfficialLibraryID,
		Name:    "Official add-ons",
		URL:     url,
		Enabled: true,
		Policy: VerificationPolicy{
			RequireSignature: true,
			Issuer:           "https://token.actions.githubusercontent.com",
			Identity:         officialSignerPrefix + ref,
		},
	}
}

// isOfficialAddonURL reports whether a stored URL is one the shipped library
// has used: the master index or the index of a release. A library whose URL is
// anything else was edited by the admin.
func isOfficialAddonURL(url string) bool {
	if url == OfficialLibraryURL {
		return true
	}
	rest, ok := strings.CutPrefix(url, officialReleaseURLPrefix)
	if !ok {
		return false
	}
	version, asset, ok := strings.Cut(rest, "/")
	return ok && asset == OfficialReleaseAsset && releaseVersionRE.MatchString(version)
}

// IsOfficialAddonURL reports whether url is the index of the official add-on
// library that LocalAI itself ships: the master index or the index of a release.
func IsOfficialAddonURL(url string) bool { return isOfficialAddonURL(url) }

// IsOfficialPackage reports whether an installed package came from the
// official add-on library with its signature checked: the receipt names the
// official library at an address it has used, and the package was verified
// with sigstore.
func IsOfficialPackage(sourceID, sourceURL, verification string) bool {
	return sourceID == OfficialLibraryID && verification == "sha256+sigstore" && isOfficialAddonURL(sourceURL)
}

// IsOfficialSigner reports whether identity is the signer the shipped add-on
// library has used: the packaging workflow on master or on a release tag.
func IsOfficialSigner(identity string) bool {
	ref, ok := strings.CutPrefix(identity, officialSignerPrefix)
	if !ok {
		return false
	}
	tag, isTag := strings.CutPrefix(ref, "refs/tags/")
	return ref == "refs/heads/master" || (isTag && releaseVersionRE.MatchString(tag))
}

// IsOfficialSource reports whether a library is the official add-on library:
// it has the official ID and an address that the shipped library has used. The
// ID alone is not enough, since an administrator names libraries freely.
func IsOfficialSource(id, url string) bool {
	return id == OfficialLibraryID && isOfficialAddonURL(url)
}

const (
	// OfficialBackendLibraryID is the source ID of the backend library.
	OfficialBackendLibraryID = "official-backends"
	// OfficialBackendLibraryURL is the YAML index of the backends, kept in this
	// repository at gallery/backends/index.yaml. It is the source of truth;
	// backend/index.yaml is generated from it.
	OfficialBackendLibraryURL = "https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/backends/index.yaml"
)

// OfficialBackendLibrary is the library of the backends of the backend gallery.
// A backend installed through the library route (the catalog and the backend
// library installer) must carry the signature of the backend merge workflow,
// from master or from a tag. A build reads either this library or the backend
// gallery by default, as the build says (see core/library.BackendSource).
func OfficialBackendLibrary() Source {
	return Source{
		ID:      OfficialBackendLibraryID,
		Name:    "Official backend library",
		URL:     OfficialBackendLibraryURL,
		Enabled: true,
		Kind:    KindBackend,
		Policy: VerificationPolicy{
			RequireSignature: true,
			Issuer:           "https://token.actions.githubusercontent.com",
			IdentityRegex:    `^https://github\.com/mudler/LocalAI/\.github/workflows/backend_merge\.yml@refs/(heads/master|tags/.+)$`,
		},
	}
}

const (
	// OfficialModelLibraryID is the source ID of the model library.
	OfficialModelLibraryID = "official-models"
	// OfficialModelLibraryURL is the YAML index of the models, kept in this
	// repository at gallery/models/index.yaml. It is the source of truth;
	// gallery/index.yaml is generated from it.
	OfficialModelLibraryURL = "https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/models/index.yaml"
)

const (
	// OfficialModelLibraryMirrorURL and OfficialBackendLibraryMirrorURL serve
	// the same bytes as the two library files above from the LocalAI index
	// mirror, so a start does not depend on GitHub raw being up. Each answer is
	// the library file unchanged, so the mirror adds no trust of its own: the
	// sha256 of model files, the signature policy of the backend images and
	// the digests in the entries are checked as they are for the GitHub copy.
	OfficialModelLibraryMirrorURL   = "https://index.localai.io/model-library"
	OfficialBackendLibraryMirrorURL = "https://index.localai.io/backend-library"
)

// OfficialIndexMirrors maps the address of an official library index to the
// addresses that serve the same file and are tried before it, in order. Only
// the two official defaults are listed. The key stays the identity of the
// source (a saved source, its receipts and its cache are named by it); only
// the order of the fetch changes. It is a variable so a test can serve the
// addresses it needs.
var OfficialIndexMirrors = map[string][]string{
	OfficialModelLibraryURL:   {OfficialModelLibraryMirrorURL},
	OfficialBackendLibraryURL: {OfficialBackendLibraryMirrorURL},
}

// PreferredIndexMirrors returns the mirrors to try before url, or nil when url
// is not an address of an official library index. A source an admin pointed at
// another address, or a source that sends a credential, is never given one.
func PreferredIndexMirrors(url string) []string { return OfficialIndexMirrors[url] }

// OfficialModelLibrary is the library of the models of the model gallery. It
// has no signature policy of its own; the sha256 of each model file is checked
// on install.
func OfficialModelLibrary() Source {
	return Source{ID: OfficialModelLibraryID, Name: "Official model library", URL: OfficialModelLibraryURL, Enabled: true, Kind: KindModel}
}
