// SPDX-License-Identifier: MIT

// Package mail holds the manifest of the Mail add-on, so that its runtime
// checks what it reports against the same declarations the host reads.
package mail

import _ "embed"

// Manifest is the manifest.json of the add-on.
//
//go:embed manifest.json
var Manifest []byte
