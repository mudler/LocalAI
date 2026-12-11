// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Home widgets", func() {
	widget := func() Widget {
		return Widget{ID: "overview", Component: "OverviewWidget",
			Title: &Localized{ByLanguage: map[string]string{"en": "Overview"}}, Description: &Localized{Text: "What is new."},
			Sizes: []string{"s", "m", "l"}, DefaultSize: "l"}
	}
	with := func(widgets ...Widget) Manifest {
		m, e := ParseManifest(fixture())
		Expect(e).NotTo(HaveOccurred())
		m.Capabilities.UI = &UI{Entry: "ui.js", SDK: VersionRange{Min: 1, Max: 2}, Widgets: widgets}
		m.FeatureLevel = WidgetsFeatureLevel
		return m
	}
	host := func() HostCompatibility {
		h := compatible()
		if h.SDK == 0 {
			h.SDK = HostSDKVersion
		}
		return h
	}
	valid := func(m Manifest) error { return ValidateManifest(m, host()) }

	It("accepts up to four widgets of a UI that has no page", func() {
		var list []Widget
		for _, id := range []string{"a", "b-2", "3c", strings.Repeat("d", 40)} {
			w := widget()
			w.ID = id
			list = append(list, w)
		}
		Expect(valid(with(list...))).To(Succeed())
		extra := widget()
		extra.ID = "fifth"
		Expect(valid(with(append(list, extra)...))).To(MatchError(ContainSubstring("at most 4 widgets")))
	})

	It("refuses a widget that breaks a rule", func() {
		cases := map[string]func(*Widget){
			"empty id":               func(w *Widget) { w.ID = "" },
			"upper case id":          func(w *Widget) { w.ID = "Overview" },
			"id with a leading dash": func(w *Widget) { w.ID = "-a" },
			"long id":                func(w *Widget) { w.ID = strings.Repeat("a", 41) },
			"component name":         func(w *Widget) { w.Component = "overview" },
			"no component":           func(w *Widget) { w.Component = "" },
			"no title":               func(w *Widget) { w.Title = nil },
			"markup in the title":    func(w *Widget) { w.Title = &Localized{Text: "<b>x</b>"} },
			"no description":         func(w *Widget) { w.Description = nil },
			"empty description":      func(w *Widget) { w.Description = &Localized{ByLanguage: map[string]string{}} },
			"no size":                func(w *Widget) { w.Sizes = nil },
			"unknown size":           func(w *Widget) { w.Sizes = []string{"l", "xl"} },
			"repeated size":          func(w *Widget) { w.Sizes = []string{"l", "l"} },
			"no default size":        func(w *Widget) { w.DefaultSize = "" },
			"default not offered":    func(w *Widget) { w.Sizes, w.DefaultSize = []string{"s"}, "l" },
		}
		for name, change := range cases {
			w := widget()
			change(&w)
			Expect(valid(with(w))).NotTo(Succeed(), name)
		}
		Expect(valid(with(widget(), widget()))).To(MatchError(ContainSubstring("duplicate widget")))
	})

	It("needs featureLevel 31, and a level 30 host refuses it", func() {
		Expect(WidgetsFeatureLevel).To(Equal(uint64(31)))
		Expect(HostFeatureLevel).To(BeNumerically(">=", WidgetsFeatureLevel))
		m := with(widget())
		Expect(m.usedFeatureLevel()).To(Equal(WidgetsFeatureLevel))
		m.FeatureLevel = 30
		Expect(valid(m)).To(MatchError(ContainSubstring("must declare featureLevel 31")))
		m = with(widget())
		h := host()
		h.FeatureLevel = 30
		Expect(ValidateManifest(m, h)).To(MatchError("needs a newer LocalAI"))
	})

	It("reads the exact keys of a widget and keeps them through a round trip", func() {
		raw, e := json.Marshal(widget())
		Expect(e).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"defaultSize":"l"`))
		var back Widget
		Expect(json.Unmarshal(raw, &back)).To(Succeed())
		Expect(back).To(Equal(widget()))
		for _, bad := range []string{`{"id":"a","Component":"A"}`, `{"id":"a","props":{}}`, `{"id":"a","id":"b"}`} {
			Expect(json.Unmarshal([]byte(bad), &back)).NotTo(Succeed(), bad)
		}
		var ui UI
		Expect(json.Unmarshal([]byte(`{"entry":"ui.js","Widgets":[]}`), &ui)).NotTo(Succeed())
	})

	It("accepts the example widgets of the UI fixture add-on", func() {
		raw, e := os.ReadFile("../../../tests/addons/fixture/ui/slots/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		m, e := ParseManifest(raw)
		Expect(e).NotTo(HaveOccurred())
		Expect(m.FeatureLevel).To(Equal(WidgetsFeatureLevel))
		Expect(m.Capabilities.UI.Widgets).To(HaveLen(2))
		fixtureHost := host()
		fixtureHost.OS, fixtureHost.Arch = m.OS, m.Arch
		fixtureHost.Host, fixtureHost.API, fixtureHost.Protocol, fixtureHost.DataFormat = m.Host.Max, m.API.Max, m.Protocol.Max, m.DataFormat.Max
		Expect(ValidateManifest(m, fixtureHost)).To(Succeed())
	})
})
