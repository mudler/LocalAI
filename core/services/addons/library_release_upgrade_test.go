//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	officialIssuer = "https://token.actions.githubusercontent.com"
	officialTag    = "https://github.com/mudler/LocalAI/.github/workflows/addons-package.yml@refs/tags/"
	foreignSigner  = "https://github.com/someone/else/.github/workflows/addons-package.yml@refs/tags/v5.3.1"
)

func releaseIndex(tag string) string {
	return "https://github.com/mudler/LocalAI/releases/download/" + tag + "/addons-index.yaml"
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// releaseRig installs the add-on "sample" from a library whose address names a
// release, as the official library does, and then moves the library on.
type releaseRig struct {
	*moveRig
	source string
}

func newReleaseRig(source string) *releaseRig {
	GinkgoHelper()
	r := &releaseRig{moveRig: newMoveRig(false, nil), source: source}
	// A release index is read from GitHub; serve it from the fixture library.
	previous := catalog.IndexTransport
	DeferCleanup(func() { catalog.IndexTransport = previous })
	local := strings.TrimPrefix(r.lib.server.URL, "http://")
	catalog.IndexTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		out := req.Clone(req.Context())
		out.URL.Scheme, out.URL.Host, out.URL.Path, out.Host = "http", local, "/library.yaml", local
		return http.DefaultTransport.RoundTrip(out)
	})
	return r
}

// release publishes version at url, signed by identity.
func (r *releaseRig) release(url, version, identity string) {
	GinkgoHelper()
	artifact := "oci://" + r.repo + ":" + version
	digest := pushFixture(artifact, "build-"+version, manifestOf(version, 2))
	signature, e := r.authority.Bundle(strings.TrimPrefix(digest, "sha256:"), identity, officialIssuer)
	Expect(e).NotTo(HaveOccurred())
	attachSignature(r.repo, digest, signature)
	r.lib.mu.Lock()
	r.lib.releases = []catalog.Release{{ID: "sample", Name: "Sample", Version: version, Artifact: artifact, Digest: digest, OS: "linux", Arch: "amd64"}}
	r.lib.mu.Unlock()
	Expect(r.lib.sources.Save(ctx, actor, catalog.Source{ID: r.source, Name: "Library", URL: url, Enabled: true, AllowLoopbackHTTP: true,
		Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: officialIssuer, Identity: identity}})).To(Succeed())
	_, e = r.lib.sources.Refresh(ctx, r.source)
	Expect(e).NotTo(HaveOccurred())
}

func (r *releaseRig) submit(action, version string) (OperationStatus, error) {
	return r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: action, SourceID: r.source, Version: version})
}

var _ = Describe("upgrading an add-on across release libraries while host grants are locked", Label("updates"), func() {
	DescribeTable("the real upgrade",
		func(source, fromURL, fromSigner, toURL, toSigner string, allowed bool) {
			r := newReleaseRig(source)
			r.release(fromURL, "5.3.0", fromSigner)
			_, e := r.submit("install", "5.3.0")
			Expect(e).NotTo(HaveOccurred())
			r.m.LockHostGrants()
			r.release(toURL, "5.3.1", toSigner)

			st, e := r.submit("upgrade", "5.3.1")
			receipt, ok := currentReceipt(r.status())
			Expect(ok).To(BeTrue())
			if allowed {
				Expect(e).NotTo(HaveOccurred())
				Expect(receipt.Manifest.Version).To(Equal("5.3.1"))
				return
			}
			var refusal *HostRequirementsRefusal
			Expect(errors.As(e, &refusal)).To(BeTrue(), "%v", e)
			Expect(refusal.SourceChanged).To(BeTrue())
			Expect(st.FailureCode).To(Equal("approval_required"))
			Expect(receipt.Manifest.Version).To(Equal("5.3.0"))
		},
		Entry("the official library of the next release is the same library", catalog.OfficialLibraryID,
			releaseIndex("v5.3.0"), officialTag+"v5.3.0", releaseIndex("v5.3.1"), officialTag+"v5.3.1", true),
		Entry("a third-party library that moved is not", "team",
			releaseIndex("v5.3.0"), officialTag+"v5.3.0", releaseIndex("v5.3.1"), officialTag+"v5.3.0", false),
		Entry("a third-party library that changed its signer is not", "team",
			releaseIndex("v5.3.0"), officialTag+"v5.3.0", releaseIndex("v5.3.0"), foreignSigner, false),
		Entry("a library named official with another signer is not", catalog.OfficialLibraryID,
			releaseIndex("v5.3.0"), officialTag+"v5.3.0", releaseIndex("v5.3.1"), foreignSigner, false),
		Entry("a library named official at another address is not", catalog.OfficialLibraryID,
			releaseIndex("v5.3.0"), officialTag+"v5.3.0", "https://example.org/addons-index.yaml", officialTag+"v5.3.1", false),
	)

	// The receipts that no real install of this build writes.
	DescribeTable("the receipt of the installed package",
		func(edit func(prev, next *packages.PackageReceipt), allowed bool) {
			receipt := func(version string) packages.PackageReceipt {
				return packages.PackageReceipt{SourceID: catalog.OfficialLibraryID, SourceURL: releaseIndex("v" + version), Verification: "sha256+sigstore",
					Policy:   &catalog.VerificationPolicy{RequireSignature: true, Issuer: officialIssuer, Identity: officialTag + "v" + version},
					Manifest: contract.Manifest{ID: "sample", Version: version}}
			}
			prev, next := receipt("5.3.0"), receipt("5.3.1")
			edit(&prev, &next)
			m := &Manager{}
			m.LockHostGrants()
			m.journal.Addons = map[string]Status{"sample": {AddonID: "sample", Installed: true, Generation: 1,
				Generations: []Generation{{Number: 1, Receipt: prev}}}}
			_, _, e := m.approvedGrant(ctx, LifecycleCommand{Action: "upgrade", AddonID: "sample"}, next)
			if allowed {
				Expect(e).NotTo(HaveOccurred())
				return
			}
			var refusal *HostRequirementsRefusal
			Expect(errors.As(e, &refusal)).To(BeTrue(), "%v", e)
		},
		Entry("written by 5.1.x, which did not record the signer", func(p, _ *packages.PackageReceipt) { p.Policy = nil }, true),
		Entry("signed by another signer", func(p, _ *packages.PackageReceipt) { p.Policy.Identity = foreignSigner }, false),
		Entry("unsigned", func(p, _ *packages.PackageReceipt) { p.Verification, p.Policy = "sha256", nil }, false),
		Entry("replaced by a package with no recorded signer", func(_, n *packages.PackageReceipt) { n.Policy = nil }, false),
		Entry("replaced by a package of another issuer", func(_, n *packages.PackageReceipt) { n.Policy.Issuer = "https://issuer.example" }, false),
		Entry("replaced by a package signed by a pattern", func(_, n *packages.PackageReceipt) {
			n.Policy.Identity, n.Policy.IdentityRegex, n.Policy.SourceRepository = "", "^.*$", "someone/else"
		}, false),
	)
})
