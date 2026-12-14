// SPDX-License-Identifier: MIT
package contract

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the account limit feature level", func() {
	It("is level 32, and the host has it", func() {
		Expect(UserLimitFeatureLevel).To(Equal(uint64(32)))
		Expect(HostFeatureLevel).To(BeNumerically(">=", UserLimitFeatureLevel))
	})
})
