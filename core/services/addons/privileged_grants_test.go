//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// scopedAuthority allows egress.check only to the package of one identity, and
// holds the given exact operations whatever the package.
type scopedAuthority struct {
	want, pkg string
	held      []string
}

func (a scopedAuthority) ForPackage(p hostops.Package) hostops.Authority {
	a.pkg = p.Library
	return a
}
func (a scopedAuthority) Allows(_, _ string) (bool, hostops.Reason) {
	if a.pkg == a.want {
		return true, hostops.ReasonNone
	}
	return false, hostops.ReasonNotGranted
}
func (a scopedAuthority) Snapshot(string) hostops.EffectiveSet {
	return hostops.EffectiveSet{Operations: slices.Clone(a.held)}
}
func (a scopedAuthority) Entitled(string) bool { return true }

var _ = Describe("host access bound to the package", func() {
	signed := func(signer string) packages.PackageReceipt {
		r := packages.PackageReceipt{SourceID: "distro", SourceURL: "oci://registry.invalid/library", Verification: "sha256+sigstore", Digest: "sha256:abc",
			Policy: &catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.invalid", Identity: signer}}
		r.Manifest.ID = "fixture-distro"
		r.Manifest.Capabilities.HostOperations = &contract.HostOperations{Required: []string{"egress.check"}}
		return r
	}
	manager := func(a scopedAuthority) *Manager {
		m := newUpdateRig(false).m
		g := newGrantSim(m)
		Expect(g).NotTo(BeNil())
		m.authority.Store(nil)
		m.SetAuthority(a)
		return m
	}

	// Admission is what install, upgrade, a candidate start and the start of an
	// installed add-on at AttachRuntime all ask.
	It("admits a package by its own identity, not by the one installed", func() {
		bound, other := signed("a"), signed("b")
		m := manager(scopedAuthority{want: bound.LibraryIdentity()})
		m.journal.Addons["fixture-distro"] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: bound}}}
		Expect(m.admit(bound)).To(Succeed())
		Expect(m.admit(other)).NotTo(Succeed())
		Expect(m.admission("fixture-distro")).To(Succeed())
		m.journal.Addons["fixture-distro"] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: other}}}
		Expect(m.admission("fixture-distro")).NotTo(Succeed())
	})

	It("keeps the identity while an operation is pending", func() {
		other := signed("b")
		m := manager(scopedAuthority{want: signed("a").LibraryIdentity()})
		m.setPending("fixture-distro", []string{"events.emit"})
		Expect(m.admit(other)).NotTo(Succeed())
	})

	It("knows the identity of the installed package", func() {
		m := newUpdateRig(false).m
		st := Status{Installed: true, Identity: "disk:fixture-distro", Generation: 1, Generations: []Generation{{Number: 1, Receipt: signed("a")}}}
		m.noteIdentity("fixture-distro", st)
		Expect(m.TrustedPackage("fixture-distro")).To(Equal(signed("a").HostPackage()))
		st.Installed = false
		m.noteIdentity("fixture-distro", st)
		Expect(m.TrustedPackage("fixture-distro")).To(BeZero())
	})

	DescribeTable("a replacement from another signer without a review",
		func(held string, next string, refused bool) {
			prev, rc := signed("a"), signed(next)
			m := manager(scopedAuthority{want: rc.LibraryIdentity(), held: []string{held}})
			m.journal.Addons["fixture-distro"] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: prev}}}
			_, _, err := m.approvedGrant(ctx, LifecycleCommand{Action: "upgrade", AddonID: "fixture-distro"}, rc)
			var refusal *HostRequirementsRefusal
			if !refused {
				Expect(err).NotTo(HaveOccurred())
				return
			}
			Expect(errors.As(err, &refusal)).To(BeTrue())
			Expect(refusal.SourceChanged).To(BeTrue())
		},
		Entry("holding a privileged grant is held back", "credentials.set", "b", true),
		Entry("holding only other grants behaves as before", "egress.check", "b", false),
		Entry("from the same signer goes on", "credentials.set", "a", false),
	)

	DescribeTable("an unsigned file that replaces another without a review",
		func(held, digest string, refused bool) {
			unsigned := func(d string) packages.PackageReceipt {
				r := signed("a")
				r.SourceID, r.SourceURL, r.Verification, r.Policy, r.Digest = "local-file", "", "local-file", nil, d
				return r
			}
			rc := unsigned(digest)
			m := manager(scopedAuthority{want: "", held: []string{held}})
			m.journal.Addons["fixture-distro"] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: unsigned("sha256:aa")}}}
			_, _, err := m.approvedGrant(ctx, LifecycleCommand{Action: "install", AddonID: "fixture-distro"}, rc)
			var refusal *HostRequirementsRefusal
			Expect(errors.As(err, &refusal)).To(Equal(refused))
		},
		Entry("holding a privileged grant is held back", "credentials.set", "sha256:bb", true),
		Entry("holding other grants goes on", "egress.check", "sha256:bb", false),
		Entry("with the same bytes goes on", "credentials.set", "sha256:aa", false),
	)

	// An index names no verified signer, so it cannot say what the deployment
	// grants: the package is staged instead.
	It("does not preview a privileged request from the library index", func() {
		release := func(op string) catalog.Release {
			return catalog.Release{ID: "fixture-distro", Version: "1.0.0", Digest: "sha256:abc", HostOperations: &contract.HostOperations{Optional: []string{op}}}
		}
		_, ok := indexHint(release("egress.check"))
		Expect(ok).To(BeTrue())
		_, ok = indexHint(release("system.info"))
		Expect(ok).To(BeFalse())
	})

	It("ships no privileged first-install default", func() {
		for _, ops := range officialInstallDefaults {
			Expect(slices.ContainsFunc(ops, hostops.Privileged)).To(BeFalse())
		}
	})
})
