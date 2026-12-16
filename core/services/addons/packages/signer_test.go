// SPDX-License-Identifier: MIT
package packages_test

import (
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the signer of a receipt", func() {
	policy := catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.invalid", IdentityRegex: "^a$", SourceRepository: "https://code.invalid/o/r"}
	receipt := func(edit func(*catalog.VerificationPolicy)) packages.PackageReceipt {
		p := policy
		edit(&p)
		return packages.PackageReceipt{Signer: p.SourceRepository, Policy: &p}
	}
	same := func(*catalog.VerificationPolicy) {}

	DescribeTable("is the whole verified policy",
		func(edit func(*catalog.VerificationPolicy)) {
			next := receipt(edit)
			next.Signer = policy.SourceRepository
			Expect(receipt(same).SameSigner(next)).To(BeFalse())
		},
		Entry("issuer", func(p *catalog.VerificationPolicy) { p.Issuer = "https://elsewhere.invalid" }),
		Entry("identity pattern", func(p *catalog.VerificationPolicy) { p.IdentityRegex = "^.*$" }),
		Entry("identity", func(p *catalog.VerificationPolicy) { p.Identity, p.IdentityRegex = "a", "" }),
		Entry("source repository", func(p *catalog.VerificationPolicy) { p.SourceRepository = "https://code.invalid/o/s" }),
	)

	It("is the label for a receipt written without the policy", func() {
		old := packages.PackageReceipt{Signer: policy.SourceRepository}
		Expect(old.SameSigner(receipt(same))).To(BeTrue())
		Expect(receipt(same).SameSigner(old)).To(BeTrue())
		Expect(old.SameSigner(packages.PackageReceipt{Signer: "someone"})).To(BeFalse())
	})
})
