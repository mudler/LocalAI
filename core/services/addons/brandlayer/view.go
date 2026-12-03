// SPDX-License-Identifier: MIT
package brandlayer

// MaxAssetBytes caps one branding image, whoever provides it. Logos
// and favicons are tiny in practice; this keeps a mistake from filling the disk.
const MaxAssetBytes = 5 * 1024 * 1024 // 5 MiB

// AssetMimeTypes are the image types a branding asset may have, with
// the file extension of each. Anything else, HTML above all, is never served
// back as a logo.
var AssetMimeTypes = map[string]string{
	"image/png":                ".png",
	"image/jpeg":               ".jpg",
	"image/svg+xml":            ".svg",
	"image/webp":               ".webp",
	"image/x-icon":             ".ico",
	"image/vnd.microsoft.icon": ".ico",
}

// DefaultURLs are the asset slots, each with the bundled image the UI
// shows when nothing replaces it.
var DefaultURLs = map[string]string{
	"logo":            "/static/logo.png",
	"logo_horizontal": "/static/logo_horizontal.png",
	"favicon":         "/favicon.svg",
}

// VersionPrefix starts the ?v= of an asset URL that the add-on
// layer provides. The Settings page tells such an image from one of the
// administrator by it: only the administrator's can be reset there.
const VersionPrefix = "addon-"

// View is what an add-on set over the bundled branding. An empty
// field sets nothing.
type View struct {
	InstanceName    string
	InstanceTagline string
	AccentLight     string
	AccentDark      string
	// Assets is keyed by the kinds of DefaultURLs.
	Assets map[string]ViewAsset
}

// ViewAsset is one image of the layer. Data is read-only.
type ViewAsset struct {
	ContentType string
	// Version changes with the bytes, so a browser cache does not outlive them.
	Version string
	Data    []byte
}
