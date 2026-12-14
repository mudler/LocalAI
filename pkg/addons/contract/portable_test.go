// SPDX-License-Identifier: MIT
package contract

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable declarations", func() {
	It("gates new declarations and rejects unknown requirements or unsafe selectors", func() {
		m, e := ParseManifest(fixture())
		Expect(e).NotTo(HaveOccurred())
		p := &PortableData{References: []DataReference{{File: "people/*.json", Kind: "user", Path: "owner", Hashed: true}}}
		m.Data = &DataSettings{Portable: p}
		Expect(ValidateManifest(m, compatible())).To(HaveOccurred())
		m.FeatureLevel = PortableFeatureLevel
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		p.Requires = []string{"future"}
		Expect(ValidateManifest(m, compatible())).To(HaveOccurred())
		p.Requires = nil
		p.References[0].File = "../state"
		Expect(ValidateManifest(m, compatible())).To(HaveOccurred())
	})
})
