// SPDX-License-Identifier: MIT

// Package contacts holds the manifest of the Contacts add-on.
package contacts

import _ "embed"

// Manifest is the add-on's manifest, for its event declarations.
//
//go:embed manifest.json
var Manifest []byte
