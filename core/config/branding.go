package config

import "github.com/mudler/LocalAI/core/services/addons/brandlayer"

// BrandingLayerSource answers the layer in force now, if any.
type BrandingLayerSource interface {
	BrandingLayer() (brandlayer.View, bool)
}

// EffectiveBranding is what the UI shows: per field the administrator's value,
// then the add-on layer, then the bundled one. An empty text or colour means
// the bundled one.
type EffectiveBranding struct {
	InstanceName      string
	InstanceTagline   string
	AccentLight       string
	AccentDark        string
	LogoURL           string
	LogoHorizontalURL string
	FaviconURL        string
	DefaultLanguage   string
}

// AddonBrandingLayer returns the add-on layer in force, or the zero layer.
func (o *ApplicationConfig) AddonBrandingLayer() brandlayer.View {
	if o.BrandingLayer == nil {
		return brandlayer.View{}
	}
	l, ok := o.BrandingLayer.BrandingLayer()
	if !ok {
		return brandlayer.View{}
	}
	return l
}

// EffectiveBranding merges the administrator's branding with the add-on layer.
// Branding itself keeps the administrator's values only, so that saving the
// settings never turns a value of an add-on into one of the administrator.
func (o *ApplicationConfig) EffectiveBranding() EffectiveBranding {
	b, layer := o.Branding, o.AddonBrandingLayer()
	asset := func(kind, file string) string {
		if a, ok := layer.Assets[kind]; ok && file == "" {
			return "/branding/asset/" + kind + "?v=" + brandlayer.VersionPrefix + a.Version
		}
		return o.BrandingAssetURL(kind, file, brandlayer.DefaultURLs[kind])
	}
	first := func(admin, addon string) string {
		if admin != "" {
			return admin
		}
		return addon
	}
	return EffectiveBranding{
		InstanceName:      first(b.InstanceName, layer.InstanceName),
		InstanceTagline:   first(b.InstanceTagline, layer.InstanceTagline),
		AccentLight:       layer.AccentLight,
		AccentDark:        layer.AccentDark,
		LogoURL:           asset("logo", b.LogoFile),
		LogoHorizontalURL: asset("logo_horizontal", b.LogoHorizontalFile),
		FaviconURL:        asset("favicon", b.FaviconFile),
		DefaultLanguage:   b.DefaultLanguage,
	}
}
