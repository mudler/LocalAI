// SPDX-License-Identifier: MIT

// Package nextcloud holds the manifest of the Nextcloud add-on, so that its
// runtime and its tests check what they report against the same declarations
// the host reads.
package nextcloud

import _ "embed"

// Manifest is the manifest.json of the add-on.
//
//go:embed manifest.json
var Manifest []byte
