// SPDX-License-Identifier: MIT
package brandlayer

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var (
	png, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	svg    = []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!-- a mark --><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8"/></svg>`)
	jpeg = []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0}
	webp = []byte("RIFF\x04\x00\x00\x00WEBPVP8 ")
	ico  = []byte{0, 0, 1, 0, 1, 0, 16, 16, 0, 0, 1, 0, 32, 0}
)

var _ = Describe("Branding input", func() {
	DescribeTable("takes an image whose content is of the declared type",
		func(mediaType string, data []byte) { Expect(CheckAsset("logo", mediaType, data)).To(Succeed()) },
		Entry("png", "image/png", png),
		Entry("svg", "image/svg+xml", svg),
		Entry("jpeg", "image/jpeg", jpeg),
		Entry("webp", "image/webp", webp),
		Entry("ico", "image/x-icon", ico),
		Entry("ico under its other name", "image/vnd.microsoft.icon", ico),
	)

	DescribeTable("refuses an image",
		func(kind, mediaType string, data []byte) {
			Expect(CheckAsset(kind, mediaType, data)).To(MatchError(ErrInvalid))
		},
		Entry("of an unknown kind", "banner", "image/png", png),
		Entry("of a path as kind", "../logo", "image/png", png),
		Entry("of an unlisted type", "logo", "text/html", []byte("<html></html>")),
		Entry("that is HTML declared as png", "logo", "image/png", []byte("<html><script></script></html>")),
		Entry("that is HTML declared as svg", "logo", "image/svg+xml", []byte("<html><body></body></html>")),
		Entry("that is png declared as svg", "logo", "image/svg+xml", png),
		Entry("that is svg declared as png", "logo", "image/png", svg),
		Entry("of svg that is not well formed", "logo", "image/svg+xml", []byte("<svg><g></svg>")),
		Entry("of svg with content after the root", "logo", "image/svg+xml", []byte("<svg></svg><html></html>")),
		Entry("of svg with text before the root", "logo", "image/svg+xml", []byte("hello<svg></svg>")),
		Entry("of an svg root of another namespace", "logo", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/1999/xhtml"/>`)),
		Entry("that is empty", "logo", "image/png", []byte{}),
		Entry("over the size limit", "logo", "image/png", append(bytes.Clone(png), make([]byte, MaxAssetBytes)...)),
	)

	It("takes an image of exactly the size limit", func() {
		data := append(bytes.Clone(png), make([]byte, MaxAssetBytes-len(png))...)
		Expect(CheckAsset("logo", "image/png", data)).To(Succeed())
	})

	DescribeTable("refuses a layer with",
		func(l Layer) {
			Expect(l.Check()).To(MatchError(ErrInvalid))
		},
		Entry("nothing in it", Layer{}),
		Entry("a name of 65 characters", Layer{Name: strings.Repeat("é", 65)}),
		Entry("a name with a line break", Layer{Name: "a\nb"}),
		Entry("a name with a bidi override", Layer{Name: "a\u202eb"}),
		Entry("a name with a bidi isolate", Layer{Name: "a\u2067b"}),
		Entry("a name with a zero width character", Layer{Name: "a\u200bb"}),
		Entry("a name with a line separator", Layer{Name: "a\u2028b"}),
		Entry("a name of spaces", Layer{Name: "   "}),
		Entry("a name that is not text", Layer{Name: "a\ufffdb"}),
		Entry("a tagline of 161 characters", Layer{Tagline: strings.Repeat("a", 161)}),
		Entry("a tagline with a tab", Layer{Tagline: "a\tb"}),
		Entry("a short colour", Layer{AccentLight: "#fff"}),
		Entry("a colour name", Layer{AccentLight: "red"}),
		Entry("CSS after a colour", Layer{AccentDark: "#000000;} body{display:none"}),
		Entry("a line break after a colour", Layer{AccentDark: "#000000\n"}),
	)

	It("takes the zero width joiners that scripts and emoji need", func() {
		Expect(Layer{Name: "a\u200cb \u200d"}.Check()).To(Succeed())
		Expect(Layer{Name: "\u200d"}.Check()).To(MatchError(ErrInvalid))
	})

	It("takes the longest name and plain text of any script", func() {
		l := Layer{Name: strings.Repeat("é", 64), Tagline: "Réponses locales, 本地", AccentLight: "#ABCdef"}
		Expect(l.Check()).To(Succeed())
	})
})

var _ = Describe("Branding layer store", func() {
	var (
		dir     string
		holds   map[string]string
		order   []string
		revoked map[string]bool
		m       *Manager
	)
	open := func() *Manager {
		return Open(dir, func(id string) string { return holds[id] }, func(id string) bool { return revoked[id] }, order)
	}
	installed := func(ids ...string) map[string]managedcreds.Installed {
		out := map[string]managedcreds.Installed{}
		for _, id := range ids {
			out[id] = managedcreds.Installed{Key: "k-" + id, Enabled: true}
		}
		return out
	}
	layer := func(name string) Layer {
		return Layer{Name: name, AccentLight: "#106b5c", Assets: map[string]Asset{"logo": {MediaType: "image/svg+xml", Data: svg}}}
	}
	name := func(m *Manager) string {
		l, _ := m.BrandingLayer()
		return l.InstanceName
	}
	file := func() string { return filepath.Join(dir, "layer.json") }

	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "branding", "addon")
		holds = map[string]string{"one": "k-one", "two": "k-two"}
		order = []string{"one", "two"}
		revoked = map[string]bool{}
		m = open()
		m.Sync(installed("one", "two"))
	})

	It("keeps the layer across a restart in one file with no name of the add-on's", func() {
		Expect(m.Set("one", "k-one", layer("Example Box"))).To(Succeed())
		again := open()
		again.Sync(installed("one"))
		got, ok := again.BrandingLayer()
		Expect(ok).To(BeTrue())
		Expect(got.InstanceName).To(Equal("Example Box"))
		Expect(got.AccentLight).To(Equal("#106b5c"))
		Expect(got.Assets["logo"].ContentType).To(Equal("image/svg+xml"))
		Expect(got.Assets["logo"].Data).To(Equal(svg))
		Expect(got.Assets["logo"].Version).NotTo(BeEmpty())
		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].Name()).To(Equal("layer.json"))
	})

	It("replaces the whole layer on the next set", func() {
		Expect(m.Set("one", "k-one", layer("Example Box"))).To(Succeed())
		Expect(m.Set("one", "k-one", Layer{Tagline: "only this"})).To(Succeed())
		got, _ := m.BrandingLayer()
		Expect(got.InstanceName).To(BeEmpty())
		Expect(got.Assets).To(BeEmpty())
		Expect(got.InstanceTagline).To(Equal("only this"))
	})

	It("refuses a package that does not hold the grant", func() {
		Expect(m.Set("one", "another", layer("x"))).To(MatchError(ErrForbidden))
		Expect(m.Set("one", "", layer("x"))).To(MatchError(ErrForbidden))
		Expect(m.Set("three", "k-three", layer("x"))).To(MatchError(ErrForbidden))
		Expect(file()).NotTo(BeAnExistingFile())
	})

	It("gives the branding to the first of the preinstall file", func() {
		Expect(m.Set("two", "k-two", layer("Two"))).To(MatchError(ErrHeld))
		delete(holds, "one")
		Expect(m.Set("two", "k-two", layer("Two"))).To(Succeed())
		// The first one gets the grant back: it holds the branding again, and
		// the layer of the other is not shown.
		holds["one"] = "k-one"
		Expect(name(m)).To(BeEmpty())
		Expect(m.Set("one", "k-one", layer("One"))).To(Succeed())
		Expect(name(m)).To(Equal("One"))
	})

	It("ranks an add-on outside the preinstall file after it, by ID", func() {
		order = nil
		m = open()
		m.Sync(installed("one", "two"))
		Expect(m.Set("two", "k-two", layer("Two"))).To(MatchError(ErrHeld))
		Expect(m.Set("one", "k-one", layer("One"))).To(Succeed())
		order = []string{"two"}
		m = open()
		m.Sync(installed("one", "two"))
		Expect(name(m)).To(BeEmpty())
		Expect(m.Set("two", "k-two", layer("Two"))).To(Succeed())
	})

	DescribeTable("removes the layer",
		func(change func()) {
			Expect(m.Set("one", "k-one", layer("Example Box"))).To(Succeed())
			change()
			Expect(name(m)).To(BeEmpty())
			Expect(file()).NotTo(BeAnExistingFile())
		},
		Entry("on uninstall", func() { m.Sync(installed()) }),
		Entry("on disable", func() {
			m.Sync(map[string]managedcreds.Installed{"one": {Key: "k-one"}})
		}),
		Entry("when another package takes the place", func() {
			m.Sync(map[string]managedcreds.Installed{"one": {Key: "other", Enabled: true}})
		}),
		Entry("on a revoke seen by a journal sync", func() { delete(holds, "one"); revoked["one"] = true; m.Sync(installed("one")) }),
		Entry("on a revoke seen by a grant change", func() { delete(holds, "one"); revoked["one"] = true; m.Prune() }),
		Entry("on clear", func() { Expect(m.Clear("one")).To(Succeed()) }),
	)

	It("hides the layer at once when the grant goes, before any sync", func() {
		Expect(m.Set("one", "k-one", layer("Example Box"))).To(Succeed())
		delete(holds, "one")
		Expect(name(m)).To(BeEmpty())
	})

	It("keeps the file when the grant cannot be told, and shows it again after", func() {
		Expect(m.Set("one", "k-one", layer("Example Box"))).To(Succeed())
		delete(holds, "one")
		m.Sync(installed("one"))
		m.Prune()
		Expect(name(m)).To(BeEmpty())
		Expect(file()).To(BeAnExistingFile())
		holds["one"] = "k-one"
		Expect(name(m)).To(Equal("Example Box"))
	})

	It("leaves the layer of another add-on on clear", func() {
		Expect(m.Set("one", "k-one", layer("One"))).To(Succeed())
		Expect(m.Clear("two")).To(Succeed())
		Expect(name(m)).To(Equal("One"))
	})

	DescribeTable("shows nothing for a damaged file and writes over it on the next set",
		func(content string) {
			Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
			Expect(os.WriteFile(file(), []byte(content), 0o600)).To(Succeed())
			m = open()
			m.Sync(installed("one"))
			_, ok := m.BrandingLayer()
			Expect(ok).To(BeFalse())
			Expect(m.Set("one", "k-one", layer("Mended"))).To(Succeed())
			Expect(name(m)).To(Equal("Mended"))
		},
		Entry("not JSON", "{{"),
		Entry("another version", `{"version":9,"addon":"one","key":"k-one","name":"x"}`),
		Entry("a bad colour", `{"version":1,"addon":"one","key":"k-one","accentLight":"red;}"}`),
		Entry("an image that is HTML", `{"version":1,"addon":"one","key":"k-one","assets":{"logo":{"mediaType":"image/png","data":"PGh0bWw+"}}}`),
	)

	It("clears a damaged file", func() {
		Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
		Expect(os.WriteFile(file(), []byte("{{"), 0o600)).To(Succeed())
		m = open()
		Expect(m.Clear("one")).To(Succeed())
		Expect(file()).NotTo(BeAnExistingFile())
	})

	It("does not follow a link planted as the layer file", func() {
		target := filepath.Join(GinkgoT().TempDir(), "target")
		Expect(os.WriteFile(target, []byte("keep"), 0o600)).To(Succeed())
		Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
		Expect(os.Symlink(target, file())).To(Succeed())
		m = open()
		m.Sync(installed("one"))
		Expect(m.Set("one", "k-one", layer("x"))).To(Succeed())
		Expect(os.ReadFile(target)).To(Equal([]byte("keep")))
	})

	It("reports a layer it cannot write, and keeps the one in force", func() {
		Expect(m.Set("one", "k-one", layer("Kept"))).To(Succeed())
		Expect(os.RemoveAll(dir)).To(Succeed())
		Expect(os.WriteFile(dir, nil, 0o600)).To(Succeed())
		Expect(m.Set("one", "k-one", layer("Lost"))).NotTo(Succeed())
		Expect(name(m)).To(Equal("Kept"))
	})
})

var _ = Describe("Branding versions", func() {
	base := func() View {
		return View{InstanceName: "n", InstanceTagline: "t", AccentLight: "#111111", AccentDark: "#222222",
			Assets: map[string]ViewAsset{
				"logo":    {ContentType: "image/svg+xml", Data: svg},
				"favicon": {ContentType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nA")},
			}}
	}
	It("is the same for equal views built in two orders", func() {
		a := base()
		b := View{InstanceName: "n", InstanceTagline: "t", AccentLight: "#111111", AccentDark: "#222222", Assets: map[string]ViewAsset{}}
		b.Assets["favicon"] = base().Assets["favicon"]
		b.Assets["logo"] = base().Assets["logo"]
		Expect(ViewVersion(a)).To(Equal(ViewVersion(b)))
		Expect(ViewVersion(a)).To(HaveLen(32))
	})
	It("ignores the per-asset version field", func() {
		a := base()
		b := base()
		x := b.Assets["logo"]
		x.Version = "other"
		b.Assets["logo"] = x
		Expect(ViewVersion(a)).To(Equal(ViewVersion(b)))
	})
	DescribeTable("changes with any field", func(change func(*View)) {
		v := base()
		change(&v)
		Expect(ViewVersion(v)).NotTo(Equal(ViewVersion(base())))
	},
		Entry("name", func(v *View) { v.InstanceName = "m" }),
		Entry("tagline", func(v *View) { v.InstanceTagline = "u" }),
		Entry("light accent", func(v *View) { v.AccentLight = "#333333" }),
		Entry("dark accent", func(v *View) { v.AccentDark = "#333333" }),
		Entry("asset kind", func(v *View) {
			v.Assets["logo_horizontal"] = v.Assets["logo"]
			delete(v.Assets, "logo")
		}),
		Entry("media type", func(v *View) {
			a := v.Assets["logo"]
			a.ContentType = "image/png"
			v.Assets["logo"] = a
		}),
		Entry("data", func(v *View) {
			a := v.Assets["logo"]
			a.Data = append(slices.Clone(a.Data), ' ')
			v.Assets["logo"] = a
		}),
	)
	It("does not confuse a field boundary", func() {
		a := View{InstanceName: "ab", InstanceTagline: "c"}
		b := View{InstanceName: "a", InstanceTagline: "bc"}
		Expect(ViewVersion(a)).NotTo(Equal(ViewVersion(b)))
	})
	It("gives the version that the store kept for an asset", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "branding", "addon")
		m := Open(dir, func(string) string { return "k" }, func(string) bool { return false }, nil)
		Expect(m.Set("x", "k", Layer{Assets: map[string]Asset{"logo": {MediaType: "image/svg+xml", Data: svg}}})).To(Succeed())
		got, _ := m.BrandingLayer()
		Expect(got.Assets["logo"].Version).To(Equal(AssetVersion(svg)))
		Expect(AssetVersion(svg)).To(HaveLen(16))
	})
	It("reports synced only after the first sync", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "branding", "addon")
		m := Open(dir, func(string) string { return "k" }, func(string) bool { return false }, nil)
		Expect(m.Synced()).To(BeFalse())
		m.Sync(map[string]managedcreds.Installed{})
		Expect(m.Synced()).To(BeTrue())
	})
})

var _ = Describe("The whole-view version contract", func() {
	// The version is compared between processes, so its value is fixed. A
	// change of this value is a change of the wire contract.
	It("keeps the value of a fixed view", func() {
		v := View{InstanceName: "n", InstanceTagline: "t", AccentLight: "#111111", AccentDark: "#222222",
			Assets: map[string]ViewAsset{
				"logo":    {ContentType: "image/svg+xml", Data: svg},
				"favicon": {ContentType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nA")},
			}}
		Expect(ViewVersion(v)).To(Equal("4e540a2e7fd4fd74f998c679493b6a6f"))
	})
})
