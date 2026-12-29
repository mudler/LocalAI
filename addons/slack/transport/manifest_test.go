// SPDX-License-Identifier: MIT
package transport_test

import (
	"os"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the thread context options of the manifest", func() {
	It("declare the count and the size, with defaults that equal the fallbacks", func() {
		raw, err := os.ReadFile("../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		k := m.Capabilities.Connector.Kinds[0]
		msgs, ok := k.Option(contract.HistoryMessagesOption)
		Expect(ok).To(BeTrue())
		bytes, ok := k.Option(contract.HistoryBytesOption)
		Expect(ok).To(BeTrue())
		for _, o := range []contract.ConnectorOption{msgs, bytes} {
			for _, v := range o.Values {
				m, b := k.ThreadContextLimits(map[string]string{o.ID: v.ID})
				Expect(m != 0 || b != 0).To(BeTrue(), "the value %s of %s must parse", v.ID, o.ID)
			}
		}
		Expect(msgs.Default).To(Equal("m30"))
		Expect(k.History.MaxMessages).To(Equal(30), "the manifest count is the fallback and equals the default of the option")
		Expect(bytes.Default).To(Equal("k8"))
	})
})
