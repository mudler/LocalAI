// SPDX-License-Identifier: MIT

// Package gmail holds the manifest of the Gmail add-on, so that its runtime
// checks what it reports against the same declarations the host reads.
package gmail

import _ "embed"

// Manifest is the manifest.json of the add-on.
//
//go:embed manifest.json
var Manifest []byte
