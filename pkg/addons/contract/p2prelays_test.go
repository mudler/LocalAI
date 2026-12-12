package contract

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the relay operations", func() {
	It("are level 34 and the host has it", func() {
		Expect(P2PRelaysFeatureLevel).To(Equal(uint64(34)))
		Expect(HostFeatureLevel).To(BeNumerically(">=", P2PRelaysFeatureLevel))
	})

	It("let credential hosts stand on the relay credential operation alone", func() {
		m := Manifest{FeatureLevel: 17}
		m.Capabilities.CredentialHosts = []string{"relay.example.test"}
		m.Capabilities.HostOperations = &HostOperations{Optional: []string{OpP2PRelayCredentialSet}}
		Expect(m.validateCredentialHosts()).To(Succeed())
		m.Capabilities.HostOperations = &HostOperations{Optional: []string{OpP2PStatus}}
		Expect(m.validateCredentialHosts()).To(HaveOccurred())
	})

	It("bind the relay list to the credential hosts too", func() {
		Expect(IsCredentialSetOp(OpP2PRelaysSet)).To(BeTrue())
		m := Manifest{FeatureLevel: 17}
		m.Capabilities.CredentialHosts = []string{"relay.example.test"}
		m.Capabilities.HostOperations = &HostOperations{Required: []string{OpP2PRelaysSet}}
		Expect(m.validateCredentialHosts()).To(Succeed())
	})
})
