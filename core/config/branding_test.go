package config

import (
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fixedLayer struct{ layer brandlayer.View }

func (f fixedLayer) BrandingLayer() (brandlayer.View, bool) { return f.layer, true }

var _ = Describe("Effective branding", func() {
	layer := brandlayer.View{InstanceName: "Example Box", InstanceTagline: "Local answers", AccentLight: "#106b5c", AccentDark: "#4fd1b8",
		Assets: map[string]brandlayer.ViewAsset{"logo": {ContentType: "image/png", Version: "abc"}}}

	It("shows the bundled values with no layer and no administrator value", func() {
		got := (&ApplicationConfig{}).EffectiveBranding()
		Expect(got).To(Equal(EffectiveBranding{LogoURL: "/static/logo.png", LogoHorizontalURL: "/static/logo_horizontal.png", FaviconURL: "/favicon.svg"}))
	})

	It("puts the layer over the bundled values", func() {
		got := (&ApplicationConfig{BrandingLayer: fixedLayer{layer}}).EffectiveBranding()
		Expect(got.InstanceName).To(Equal("Example Box"))
		Expect(got.InstanceTagline).To(Equal("Local answers"))
		Expect(got.AccentLight).To(Equal("#106b5c"))
		Expect(got.AccentDark).To(Equal("#4fd1b8"))
		Expect(got.LogoURL).To(Equal("/branding/asset/logo?v=addon-abc"))
		Expect(got.FaviconURL).To(Equal("/favicon.svg"))
	})

	It("puts the administrator over the layer, field by field", func() {
		o := &ApplicationConfig{BrandingLayer: fixedLayer{layer}, Branding: BrandingConfig{InstanceName: "Ours", LogoFile: "logo.svg"}}
		got := o.EffectiveBranding()
		Expect(got.InstanceName).To(Equal("Ours"))
		Expect(got.InstanceTagline).To(Equal("Local answers"))
		Expect(got.LogoURL).To(Equal("/branding/asset/logo"))
		// The administrator's own values are not touched by the merge.
		Expect(o.Branding.InstanceTagline).To(BeEmpty())
	})
})
