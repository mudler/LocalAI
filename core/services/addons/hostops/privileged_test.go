// SPDX-License-Identifier: MIT
package hostops_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
)

var _ = Describe("a static authority", func() {
	// A fixed prefix map knows nothing about the package that runs, so it
	// cannot bind a privileged grant to one.
	It("never allows a privileged operation", func() {
		a := hostops.NewStaticAuthority(map[string][]string{"fixture-distro": {"system.", "egress."}})
		ok, _ := a.Allows("fixture-distro", "system.info")
		Expect(ok).To(BeFalse())
		ok, _ = a.Allows("fixture-distro", "egress.check")
		Expect(ok).To(BeTrue())
		Expect(a.Snapshot("fixture-distro").Prefixes).To(Equal([]string{"egress."}))
		only := hostops.NewStaticAuthority(map[string][]string{"fixture-distro": {"system."}})
		Expect(only.Entitled("fixture-distro")).To(BeFalse())
	})
})

var _ = Describe("a prefix wider than the privileged names", func() {
	It("is not drawn where it would list a refused operation", func() {
		a := hostops.NewStaticAuthority(map[string][]string{"fixture-distro": {"models.", "client."}})
		Expect(a.Snapshot("fixture-distro").Prefixes).To(Equal([]string{"client."}))
	})
})
