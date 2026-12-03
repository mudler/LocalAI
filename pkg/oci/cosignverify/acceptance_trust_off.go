//go:build !localai_acceptance_trust

// SPDX-License-Identifier: MIT
package cosignverify

// AcceptanceTrustBuild is true only in a binary built with the tag
// localai_acceptance_trust, which only the acceptance suites use. Every other
// build trusts public Sigstore.
const AcceptanceTrustBuild = false
