//go:build localai_acceptance_trust

// SPDX-License-Identifier: MIT
package cosignverify

import (
	"os"

	"github.com/mudler/xlog"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
)

// AcceptanceTrustedRootEnv names a trusted_root.json that replaces the public
// Sigstore trust of a binary built with the tag localai_acceptance_trust.
// Only the acceptance suites build with that tag: they sign with a test
// authority, which public Sigstore does not know. A release build never has
// the tag, so this file is not part of it.
const AcceptanceTrustedRootEnv = "LOCALAI_ACCEPTANCE_TRUSTED_ROOT"

// AcceptanceTrustWarning is logged when the binary replaces the public
// Sigstore trust, so a test build that reaches a real machine is seen.
const AcceptanceTrustWarning = "TEST BUILD: signatures are verified against a test trusted root, not public Sigstore. Do not use this binary in production"

// AcceptanceTrustBuild is true only in a binary built with the tag.
const AcceptanceTrustBuild = true

func init() {
	path := os.Getenv(AcceptanceTrustedRootEnv) //nolint:forbidigo // test-only build tag, read once at start
	if path == "" {
		return
	}
	trusted, err := root.NewTrustedRootFromPath(path)
	if err != nil {
		panic("cosignverify: " + AcceptanceTrustedRootEnv + ": " + err.Error())
	}
	// init of xlog has run (this package imports it), so the default logger
	// writes this before the CLI sets its own.
	xlog.Warn(AcceptanceTrustWarning, "trustedRoot", path, "env", AcceptanceTrustedRootEnv)
	fetchTrustedRoot = func(*tuf.Options) (*root.TrustedRoot, error) { return trusted, nil }
}
