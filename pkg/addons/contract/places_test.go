// SPDX-License-Identifier: MIT
package contract_test

import (
	. "github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the connector op places", func() {
	It("is feature level 41", func() {
		Expect(ConnectorPlacesFeatureLevel).To(Equal(uint64(41)))
		Expect(HostFeatureLevel).To(BeNumerically(">=", ConnectorPlacesFeatureLevel))
		Expect(ConnectorOpPlaces).To(Equal("places"))
	})
})
