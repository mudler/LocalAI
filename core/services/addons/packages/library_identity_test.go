// SPDX-License-Identifier: MIT
package packages_test

import (
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the library identity of a receipt", func() {
	const (
		url      = "oci://registry.invalid/library"
		issuer   = "https://issuer.invalid"
		identity = "https://code.invalid/o/r/.github/workflows/release.yml@refs/heads/main"
	)
	want := packages.LibraryIdentity("distro", url, "stable", issuer, identity)
	receipt := func(edit func(*packages.PackageReceipt)) packages.PackageReceipt {
		r := packages.PackageReceipt{SourceID: "distro", SourceURL: url, Channel: "stable", Verification: "sha256+sigstore",
			Signer: identity, Policy: &catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: identity}}
		edit(&r)
		return r
	}

	It("is that of the library entry it was verified against", func() {
		Expect(want).NotTo(BeEmpty())
		Expect(receipt(func(*packages.PackageReceipt) {}).LibraryIdentity()).To(Equal(want))
	})

	DescribeTable("differs",
		func(edit func(*packages.PackageReceipt)) {
			Expect(receipt(edit).LibraryIdentity()).NotTo(Equal(want))
		},
		Entry("source", func(r *packages.PackageReceipt) { r.SourceID = "other" }),
		Entry("address", func(r *packages.PackageReceipt) { r.SourceURL = url + "2" }),
		Entry("channel", func(r *packages.PackageReceipt) { r.Channel = "edge" }),
		Entry("issuer, which the signer label drops", func(r *packages.PackageReceipt) { r.Policy.Issuer = "https://elsewhere.invalid" }),
		Entry("identity", func(r *packages.PackageReceipt) { r.Policy.Identity = identity + "x" }),
	)

	It("binds a deployment grant to the complete caller policy", func() {
		key := func(pattern, caller string) string {
			return receipt(func(r *packages.PackageReceipt) {
				if pattern != "" {
					r.Policy.Identity = ""
				}
				r.Policy.IdentityRegex, r.Policy.SourceRepository = pattern, caller
			}).LibraryIdentity()
		}
		for _, pattern := range []string{"", "^shared@v[0-9]+$"} {
			pinned := key(pattern, "https://code.invalid/o/r")
			Expect(pinned).NotTo(BeEmpty())
			Expect(pinned).NotTo(Equal(key(pattern, "https://code.invalid/o/s")))
			Expect(pinned).NotTo(Equal(key(pattern, "")))
			Expect(pinned).NotTo(Equal(key("^different$", "https://code.invalid/o/r")))
		}
	})

	// What cannot be compared exactly has no identity, which matches nothing.
	DescribeTable("is empty",
		func(edit func(*packages.PackageReceipt)) {
			Expect(receipt(edit).LibraryIdentity()).To(BeEmpty())
		},
		Entry("unsigned", func(r *packages.PackageReceipt) { r.Verification = "local-file" }),
		Entry("receipt without the policy", func(r *packages.PackageReceipt) { r.Policy = nil }),
		Entry("signature not required", func(r *packages.PackageReceipt) { r.Policy.RequireSignature = false }),
		Entry("identity pattern without caller", func(r *packages.PackageReceipt) {
			r.Policy.Identity, r.Policy.IdentityRegex, r.Policy.SourceRepository = "", "^.*$", ""
		}),
		Entry("no issuer", func(r *packages.PackageReceipt) { r.Policy.Issuer = "" }),
	)

	// The address of the official library names the LocalAI release.
	It("ignores the release in the address of the official library", func() {
		official := catalog.OfficialLibrary()
		older := "https://github.com/mudler/LocalAI/releases/download/v1.0.0/addons-index.yaml"
		if !catalog.IsOfficialAddonURL(older) {
			older = catalog.OfficialLibraryURL
		}
		Expect(packages.LibraryIdentity(official.ID, official.URL, "", issuer, identity)).
			To(Equal(packages.LibraryIdentity(official.ID, older, "", issuer, identity)))
	})
})

var _ = Describe("the grant key of a receipt", func() {
	signed := func(edit func(*packages.PackageReceipt)) string {
		r := packages.PackageReceipt{SourceID: "distro", SourceURL: "oci://registry.invalid/library", Channel: "stable", Verification: "sha256+sigstore", Digest: "sha256:aa",
			Policy: &catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.invalid", IdentityRegex: "^a$", SourceRepository: "https://code.invalid/o/r"}}
		edit(&r)
		return r.GrantKey()
	}
	same := func(*packages.PackageReceipt) {}

	It("stays for another version of the same library and signer policy, patterns included", func() {
		Expect(signed(same)).NotTo(BeEmpty())
		Expect(signed(func(r *packages.PackageReceipt) { r.Digest, r.Channel = "sha256:bb", "edge" })).To(Equal(signed(same)))
		Expect(len(signed(same))).To(BeNumerically("<", 128))
	})

	DescribeTable("changes",
		func(edit func(*packages.PackageReceipt)) { Expect(signed(edit)).NotTo(Equal(signed(same))) },
		Entry("source", func(r *packages.PackageReceipt) { r.SourceID = "other" }),
		Entry("address", func(r *packages.PackageReceipt) { r.SourceURL += "2" }),
		Entry("issuer", func(r *packages.PackageReceipt) { r.Policy.Issuer += "x" }),
		Entry("pattern", func(r *packages.PackageReceipt) { r.Policy.IdentityRegex = "^.*$" }),
		Entry("exact identity", func(r *packages.PackageReceipt) { r.Policy.Identity, r.Policy.IdentityRegex = "^a$", "" }),
		Entry("source repository", func(r *packages.PackageReceipt) { r.Policy.SourceRepository += "x" }),
		Entry("no signature", func(r *packages.PackageReceipt) { r.Verification = "local-file" }),
	)

	It("is the digest of an unsigned package", func() {
		key := func(digest string) string {
			return packages.PackageReceipt{SourceID: "local-file", Verification: "local-file", Digest: digest}.GrantKey()
		}
		Expect(key("sha256:aa")).NotTo(BeEmpty())
		Expect(key("sha256:bb")).NotTo(Equal(key("sha256:aa")))
		Expect(key("")).To(BeEmpty())
	})

	It("is empty for a signed receipt without its policy", func() {
		Expect(signed(func(r *packages.PackageReceipt) { r.Policy = nil })).To(BeEmpty())
	})

	It("does not move with the release of the official library", func() {
		official := catalog.OfficialLibrary()
		key := func(url, identity string) string {
			p := official.Policy
			p.Identity = identity
			return packages.PackageReceipt{SourceID: official.ID, SourceURL: url, Verification: "sha256+sigstore", Policy: &p}.GrantKey()
		}
		base, _, _ := strings.Cut(official.Policy.Identity, "@")
		Expect(key(catalog.OfficialLibraryURL, base+"@refs/heads/master")).
			To(Equal(key("https://github.com/mudler/LocalAI/releases/download/v9.0.0/addons-index.yaml", base+"@refs/tags/v9.0.0")))
		Expect(key(catalog.OfficialLibraryURL, "https://code.invalid/other@refs/heads/master")).
			NotTo(Equal(key(catalog.OfficialLibraryURL, base+"@refs/heads/master")))
	})
})
