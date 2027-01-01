// SPDX-License-Identifier: MIT
package runtime

import (
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the add-on child environment", func() {
	It("carries the egress permission only when the administrator allowed it", func() {
		s := &Supervisor{}
		Expect(s.childEnv()).To(ContainElements("LANG=C", "TZ=UTC"))
		Expect(s.childEnv()).NotTo(ContainElement(HavePrefix(contract.EgressAllowPrivateEnv + "=")))
		allowed := false
		s.config.EgressAllowPrivate = func() bool { return allowed }
		Expect(s.childEnv()).NotTo(ContainElement(HavePrefix(contract.EgressAllowPrivateEnv + "=")))
		allowed = true
		Expect(s.childEnv()).To(ContainElement(contract.EgressAllowPrivateEnv + "=1"))
	})
})
