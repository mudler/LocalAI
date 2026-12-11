// SPDX-License-Identifier: MIT
package recovery_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func uploaded(version string, format uint64) packages.PackageReceipt {
	return packages.PackageReceipt{Digest: "sha256:" + version, SourceID: zipformat.SourceID, Verification: zipformat.Verification, Origin: zipformat.OriginLabel,
		Manifest: contract.Manifest{ID: addon, Version: version, DataFormat: contract.VersionRange{Min: 1, Max: format}}}
}

func signed(version string, format uint64) packages.PackageReceipt {
	r := receipt(version, format)
	r.Policy = &catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.example", Identity: "release@example.org"}
	return r
}

var _ = Describe("The exception that moves uploaded data to a library", func() {
	DescribeTable("accepts only a plain upload and a signed library package of the same add-on that is not older",
		func(change func(prev, next *packages.PackageReceipt), want error) {
			prev, next := uploaded("1.0.0", 2), signed("1.1.0", 2)
			change(&prev, &next)
			if want == nil {
				Expect(recovery.CheckMove(prev, next)).To(Succeed())
			} else {
				Expect(recovery.CheckMove(prev, next)).To(MatchError(want))
			}
			// The normal rule never accepts any of these.
			Expect(recovery.CheckCompatible(prev, next)).NotTo(Succeed())
		},
		Entry("the plain case", func(_, _ *packages.PackageReceipt) {}, nil),
		Entry("a scoped publisher", func(_, n *packages.PackageReceipt) {
			n.Verification = packages.PublisherVerification
			n.Publisher = &cosignverify.PublisherMatch{ProfileID: "p", Issuer: "i", Identity: "n", Repository: "r"}
		}, nil),
		Entry("an incomplete scoped publisher", func(_, n *packages.PackageReceipt) { n.Verification = packages.PublisherVerification }, recovery.ErrMoveTarget),
		Entry("a signed file as the source", func(p, _ *packages.PackageReceipt) { p.Verification, p.Signer = "sha256+sigstore", "someone" }, recovery.ErrMoveSource),
		Entry("a manually approved file as the source", func(p, _ *packages.PackageReceipt) {
			p.Verification, p.ManualApproval = packages.ManualVerification, &packages.ManualApproval{}
		}, recovery.ErrMoveSource),
		Entry("an unsigned library as the source", func(p, _ *packages.PackageReceipt) { p.SourceID, p.Verification = "library", "sha256" }, recovery.ErrMoveSource),
		Entry("a signed library as the source", func(p, _ *packages.PackageReceipt) { *p = signed("1.0.0", 2); p.SourceID = "first" }, recovery.ErrMoveSource),
		Entry("an unsigned target", func(_, n *packages.PackageReceipt) { n.Verification, n.Policy = "sha256", nil }, recovery.ErrMoveTarget),
		Entry("a signed file as the target", func(_, n *packages.PackageReceipt) { n.SourceID = zipformat.SourceID }, recovery.ErrMoveTarget),
		Entry("another add-on", func(_, n *packages.PackageReceipt) { n.Manifest.ID = "other" }, recovery.ErrIdentityChanged),
		Entry("an older version", func(p, _ *packages.PackageReceipt) { p.Manifest.Version = "1.2.0" }, recovery.ErrMoveOlder),
		Entry("0.4.0 after 0.3.6-dev.4", func(p, n *packages.PackageReceipt) { p.Manifest.Version, n.Manifest.Version = "0.3.6-dev.4", "0.4.0" }, nil),
		Entry("0.3.6-dev.4 after 0.4.0", func(p, n *packages.PackageReceipt) { p.Manifest.Version, n.Manifest.Version = "0.4.0", "0.3.6-dev.4" }, recovery.ErrMoveOlder),
		Entry("a lower data format", func(_, n *packages.PackageReceipt) { n.Manifest.DataFormat.Max = 1 }, recovery.ErrIncompatibleFormat))

	It("puts the backup back after a crash in the middle of a migration to a new format", func() {
		r := newRig(policy.ModeNamedUser, "admin", "alice")
		r.seed(4)
		r.closeDBs()
		r.host.info.Receipt = uploaded("0.1.0", 1)
		r.host.start = migrating(r)
		r.rec.SetFailpoint(upgradeFailpoint("mid-migrate", recovery.ErrCrash))
		_, e := r.rec.MoveReceipt(context.Background(), addon, staged{signed("0.2.0", 2)})
		Expect(e).To(MatchError(recovery.ErrCrash))
		r.addRow("half-migrated")
		r.host.restart()
		r.newRecovery()
		Expect(r.rec.Reconcile(context.Background())).To(Succeed())
		st, e := r.rec.Status(context.Background(), addon)
		Expect(e).NotTo(HaveOccurred())
		Expect(st.State).To(Equal("ready"))
		Expect(r.rowsIn(r.dbPath())).To(Equal(4))
		_, e = os.Stat(filepath.Join(r.root, "recovery", addon, "journal.json"))
		Expect(os.IsNotExist(e)).To(BeTrue())
	})
})
