// SPDX-License-Identifier: MIT

// Package tables holds the manifest of the Tables add-on, so that its runtime
// checks what it reports against the same declarations the host reads.
package tables

import _ "embed"

// Manifest is the manifest.json of the add-on.
//
//go:embed manifest.json
var Manifest []byte
