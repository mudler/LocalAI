// SPDX-License-Identifier: MIT
package addons

import (
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("who learns of the setup page", func() {
	It("tells an administrator and nobody else", func() {
		cfg, c, i := fixture()
		m := open(cfg, c, i)
		m.SetSetupState(func() (setupstate.Status, bool) {
			return setupstate.Status{AddonID: "fixture-distro", Page: "welcome", Pending: true}, true
		})
		Expect(m.AppSetup(ctx, actor, nil)).NotTo(BeNil())
		Expect(m.AppSetup(ctx, user, nil)).To(BeNil())
	})

	It("says nothing without a holder, or where nothing keeps the state", func() {
		cfg, c, i := fixture()
		m := open(cfg, c, i)
		Expect(m.AppSetup(ctx, actor, nil)).To(BeNil())
		m.SetSetupState(func() (setupstate.Status, bool) { return setupstate.Status{}, false })
		Expect(m.AppSetup(ctx, actor, nil)).To(BeNil())
	})

	It("reads the setup page of the installed manifest", func() {
		cfg, c, i := fixture()
		m := open(cfg, c, i)
		Expect(m.SetupPage("sample")).To(BeEmpty())
		st := Status{AddonID: "sample", Installed: true, Generation: 1}
		receipt := packages.PackageReceipt{}
		receipt.Manifest.Capabilities.UI = &contract.UI{Pages: []string{"welcome"}, Setup: "welcome"}
		st.Generations = []Generation{{Number: 1, Receipt: receipt}}
		m.noteIdentity("sample", st)
		Expect(m.SetupPage("sample")).To(Equal("welcome"))
		st.Installed = false
		m.noteIdentity("sample", st)
		Expect(m.SetupPage("sample")).To(BeEmpty())
	})
})
