// SPDX-License-Identifier: MIT
package apps

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("Home widgets in the apps list", func() {
	ui := func() *contract.UI {
		u := page("home")
		u.Widgets = []contract.Widget{{ID: "overview", Component: "OverviewWidget",
			Title:       &contract.Localized{ByLanguage: map[string]string{"en": "Overview", "it": "Panoramica"}},
			Description: &contract.Localized{Text: "What is new."}, Sizes: []string{"m", "l"}, DefaultSize: "l"}}
		return u
	}
	digested := func(enabled bool) Snapshot {
		s := snapshot("notes", enabled, "running", ui())
		s.Receipt.Digest = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		return s
	}

	It("carries the declaration with every language of its text", func() {
		got := Build([]Snapshot{digested(true)}, false)
		Expect(got[0].UI.Widgets).To(Equal([]WidgetView{{ID: "overview", Component: "OverviewWidget",
			Title: "Overview", Titles: map[string]string{"en": "Overview", "it": "Panoramica"}, Description: "What is new.",
			Sizes: []string{"m", "l"}, DefaultSize: "l"}}))
	})

	It("offers no widget of an add-on that is turned off", func() {
		Expect(Build([]Snapshot{digested(false)}, true)[0].UI).To(BeNil())
		Expect(Build([]Snapshot{digested(false)}, false)).To(BeEmpty())
	})
})
