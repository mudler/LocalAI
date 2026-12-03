// SPDX-License-Identifier: MIT
package apps

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the setup page of the list", func() {
	const id = "fixture-distro"
	running := func() App {
		return App{ID: id, Enabled: true, State: "running", UI: &UIView{Pages: []string{"home", "welcome"}}}
	}

	It("names a page of the holder only, as a path of the shell", func() {
		Expect(BuildSetup([]App{running()}, id, "welcome", true)).To(Equal(&Setup{AddonID: id, Path: "/app/addons/fixture-distro/welcome", Pending: true, Available: true}))
		Expect(BuildSetup([]App{running()}, id, "welcome", false).Pending).To(BeFalse())
	})

	DescribeTable("is not available",
		func(change func(*App)) {
			a := running()
			change(&a)
			s := BuildSetup([]App{a}, id, "welcome", true)
			Expect(s.Available).To(BeFalse())
			Expect(s.Pending).To(BeTrue())
		},
		Entry("while the process starts", func(a *App) { a.State = "starting" }),
		Entry("when it failed", func(a *App) { a.State = "failed" }),
		Entry("when it is stopped", func(a *App) { a.State = "stopped" }),
		Entry("when the add-on is off", func(a *App) { a.Enabled = false }),
		Entry("without a UI to load", func(a *App) { a.UI = nil }),
		Entry("when the UI does not hold the page", func(a *App) { a.UI.Pages = []string{"home"} }),
	)

	It("is not available when the holder is not listed", func() {
		Expect(BuildSetup(nil, id, "welcome", true).Available).To(BeFalse())
	})
})
