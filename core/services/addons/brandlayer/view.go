// SPDX-License-Identifier: MIT
package brandlayer

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"slices"
)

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

// AssetVersion is the version of one image: the first 8 bytes of the SHA-256
// of its data, in hex.
func AssetVersion(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// ViewVersion is one version for the whole view: the first 16 bytes, in hex,
// of the SHA-256 over a canonical encoding. The text fields come in fixed order
// (name, tagline, light accent, dark accent), each as a 4-byte big-endian
// length and its bytes. The assets follow, sorted by kind, each as kind, media
// type and the full SHA-256 of the data. It depends on no map order and on the
// Version field of an asset.
func ViewVersion(v View) string {
	h := sha256.New()
	field := func(b []byte) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	for _, s := range []string{v.InstanceName, v.InstanceTagline, v.AccentLight, v.AccentDark} {
		field([]byte(s))
	}
	kinds := make([]string, 0, len(v.Assets))
	for k := range v.Assets {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	for _, k := range kinds {
		a := v.Assets[k]
		sum := sha256.Sum256(a.Data)
		field([]byte(k))
		field([]byte(a.ContentType))
		field(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}
