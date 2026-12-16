// SPDX-License-Identifier: MIT
package hostops

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The approval of a privileged operation shows its title, text and risk, so a
// new one is not complete without them.
var _ = Describe("every registered privileged operation", func() {
	It("has a title, a text and a risk for the approval", func() {
		var privileged []string
		for _, op := range SupportedOperations() {
			if !Privileged(op) {
				continue
			}
			privileged = append(privileged, op)
			title, text, risk, ok := DescribeOperation(op)
			Expect(ok).To(BeTrue(), "%s has no entry in describe.go", op)
			Expect([]string{title, text, risk}).NotTo(ContainElement(BeEmpty()), op)
		}
		Expect(privileged).NotTo(BeEmpty())
	})
})
