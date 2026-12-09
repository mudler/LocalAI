// SPDX-License-Identifier: MIT
package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
)

const (
	brandingPath = "/addons/branding"
	callBranding = "branding"
)

// BrandingSource is the branding that add-ons set, as the owner holds it.
type BrandingSource interface {
	// BrandingLayer answers the view in force, if any.
	BrandingLayer() (brandlayer.View, bool)
	// Synced reports whether the add-on journal is known. Before that, "no
	// layer" is not an answer.
	Synced() bool
}

// brandingWire is the answer of the branding route. Unchanged stands alone.
type brandingWire struct {
	Unchanged bool              `json:"unchanged,omitempty"`
	Version   string            `json:"version,omitempty"`
	Present   *bool             `json:"present,omitempty"`
	Layer     *brandlayer.Layer `json:"layer,omitempty"`
}

// brandingLocal answers a pinned peer with the resolved branding. It has no
// actor: the view is public by design. It carries no add-on ID, key or grant.
func (g *Gateway) brandingLocal(w http.ResponseWriter, known string) {
	if g.Branding == nil || !g.Branding.Synced() {
		// Before the first sync an empty view only means the journal is not
		// known yet, and a frontend must keep what it shows.
		typedError(w, ErrUnavailable)
		return
	}
	view, ok := g.Branding.BrandingLayer()
	if !ok {
		view = brandlayer.View{}
	}
	version := brandlayer.ViewVersion(view)
	var out brandingWire
	switch {
	case known != "" && known == version:
		out = brandingWire{Unchanged: true}
	case !ok:
		present := false
		out = brandingWire{Version: version, Present: &present}
	default:
		present := true
		layer := brandlayer.Layer{Name: view.InstanceName, Tagline: view.InstanceTagline, AccentLight: view.AccentLight, AccentDark: view.AccentDark}
		if len(view.Assets) > 0 {
			layer.Assets = make(map[string]brandlayer.Asset, len(view.Assets))
			for kind, a := range view.Assets {
				layer.Assets[kind] = brandlayer.Asset{MediaType: a.ContentType, Data: a.Data}
			}
		}
		out = brandingWire{Version: version, Present: &present, Layer: &layer}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
