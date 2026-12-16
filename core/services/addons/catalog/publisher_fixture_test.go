// SPDX-License-Identifier: MIT
package catalog

import "github.com/mudler/LocalAI/tests/addons/fixtures/signing"

// External owner integration specs use the same local registry and Sigstore
// fixtures as the catalog specs. No trust setter is exported in production.
var PushLibraryForTest = pushLibrary
var SignArtifactForTest = signLibrary

func (s *Sources) SetTestTrust(a *signing.Authority) { s.signatureTrust = a }
