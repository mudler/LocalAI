// SPDX-License-Identifier: MIT
package contract

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("credential hosts", func() {
	DescribeTable("normalisation",
		func(in, out string) {
			got, ok := NormalizeCredentialHost(in)
			Expect(ok).To(Equal(out != ""))
			Expect(got).To(Equal(out))
		},
		Entry("lower case", "Registry.Example", "registry.example"),
		Entry("default port", "registry.example:443", "registry.example"),
		Entry("other port", "registry.example:80", "registry.example:80"),
		Entry("ipv6 default port", "[::1]:443", "[::1]"),
		Entry("path", "registry.example/team", ""),
		Entry("scheme", "https://registry.example", ""),
		Entry("userinfo", "user@registry.example", ""),
		Entry("wildcard", "*.example", ""),
		Entry("space", "registry example", ""),
		Entry("trailing dot", "registry.example.", ""),
		Entry("empty", "", ""),
	)

	It("needs the set operation, canonical names and feature level 17", func() {
		m := Manifest{FeatureLevel: 17}
		m.Capabilities.CredentialHosts = []string{"registry.example"}
		Expect(m.usedFeatureLevel()).To(Equal(uint64(17)))
		Expect(m.validateCredentialHosts()).To(HaveOccurred())
		m.Capabilities.HostOperations = &HostOperations{Optional: []string{CredentialSetOp}}
		Expect(m.validateCredentialHosts()).To(Succeed())
		for _, bad := range [][]string{{"Registry.Example"}, {"registry.example:443"}, {"a.example", "a.example"}, {"a.example/x"}} {
			m.Capabilities.CredentialHosts = bad
			Expect(m.validateCredentialHosts()).To(HaveOccurred(), "%v", bad)
		}
	})
})
