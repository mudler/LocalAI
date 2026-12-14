// SPDX-License-Identifier: MIT
package application

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("sources a frontend cannot read", func() {
	src := func(kind catalog.Kind, id string, mod func(*library.Info)) library.Info {
		in := library.Info{Kind: kind, ID: id, Name: id, URL: "https://example.test/" + id, Format: catalog.FormatGallery, Enabled: true}
		if mod != nil {
			mod(&in)
		}
		return in
	}
	fixed := func(in *library.Info) { in.Fixed = true }
	dflt := func(in *library.Info) { in.Default = true }

	app := func(frontend bool) *Application {
		cfg := &config.ApplicationConfig{DataPath: realTempDir()}
		cfg.Addons = config.AddonConfig{Enabled: true, Frontend: frontend}
		return &Application{applicationConfig: cfg}
	}
	urls := func(g []config.Gallery) []string {
		out := []string{}
		for _, x := range g {
			out = append(out, x.URL)
		}
		return out
	}
	mixed := func(version string) library.Listing {
		return library.Listing{Version: version, Sources: []library.Info{
			src(catalog.KindModel, "m-default", dflt), src(catalog.KindModel, "m-operator", nil), src(catalog.KindModel, "m-fixed", fixed),
			src(catalog.KindBackend, "b-default", dflt), src(catalog.KindBackend, "b-operator", nil), src(catalog.KindBackend, "b-fixed", fixed),
		}}
	}

	It("decides readability from the record", func() {
		Expect(frontendReadable(src(catalog.KindModel, "a", dflt))).To(BeTrue())
		Expect(frontendReadable(src(catalog.KindModel, "a", nil))).To(BeTrue())
		Expect(frontendReadable(src(catalog.KindModel, "a", fixed))).To(BeFalse())
	})

	It("drops the fixed sources on a frontend and keeps the rest", func() {
		a := app(true)
		Expect(a.applyLibraryListing(mixed("v1"))).To(Succeed())
		Expect(urls(a.applicationConfig.Galleries)).To(ConsistOf("https://example.test/m-default", "https://example.test/m-operator"))
		Expect(urls(a.applicationConfig.BackendGalleries)).To(ConsistOf("https://example.test/b-default", "https://example.test/b-operator"))
	})

	It("drops nothing on the owner or the combined role", func() {
		a := app(false)
		Expect(a.applyLibraryListing(mixed("v1"))).To(Succeed())
		Expect(urls(a.applicationConfig.Galleries)).To(ContainElement("https://example.test/m-fixed"))
		Expect(urls(a.applicationConfig.BackendGalleries)).To(ContainElement("https://example.test/b-fixed"))
		Expect(a.applicationConfig.Galleries).To(HaveLen(3))
	})

	It("keeps a gallery the frontend configures itself when the owner lists it as fixed", func() {
		a := app(true)
		a.applicationConfig.Galleries = []config.Gallery{{Name: "local", URL: "https://example.test/m-fixed"}}
		Expect(a.applyLibraryListing(mixed("v1"))).To(Succeed())
		Expect(urls(a.applicationConfig.Galleries)).To(ConsistOf("https://example.test/m-default", "https://example.test/m-operator", "https://example.test/m-fixed"))
	})

	It("leaves empty lists, without an error, when every source is fixed", func() {
		a := app(true)
		l := library.Listing{Version: "v1", Sources: []library.Info{src(catalog.KindModel, "m-fixed", fixed), src(catalog.KindBackend, "b-fixed", fixed)}}
		Expect(a.applyLibraryListing(l)).To(Succeed())
		Expect(a.applicationConfig.Galleries).To(BeEmpty())
		Expect(a.applicationConfig.BackendGalleries).To(BeEmpty())
	})

	It("applies the drop when the snapshot changes between polls", func() {
		a := app(true)
		Expect(a.applyLibraryListing(library.Listing{Version: "v1", Sources: []library.Info{src(catalog.KindModel, "m-operator", nil), src(catalog.KindModel, "m-gone", nil)}})).To(Succeed())
		Expect(urls(a.applicationConfig.Galleries)).To(ConsistOf("https://example.test/m-operator", "https://example.test/m-gone"))
		// A fixed source appears, another source disappears.
		Expect(a.applyLibraryListing(library.Listing{Version: "v2", Sources: []library.Info{src(catalog.KindModel, "m-operator", nil), src(catalog.KindModel, "m-fixed", fixed)}})).To(Succeed())
		Expect(urls(a.applicationConfig.Galleries)).To(ConsistOf("https://example.test/m-operator"))
	})
})
