//go:build localai_acceptance_trust

// SPDX-License-Identifier: MIT
package brandlayer

import (
	"os"
	"time"

	"github.com/mudler/xlog"
)

// AcceptancePollEnv names a duration, such as 1s, that replaces the intervals
// at which a frontend asks the owner for the branding layer, in a binary built
// with the tag localai_acceptance_trust. Only the acceptance suites build with
// that tag: they cannot wait 15 s for each change. A release build never has
// the tag, so this file is not part of it.
const AcceptancePollEnv = "LOCALAI_ACCEPTANCE_BRANDING_POLL"

func init() {
	raw := os.Getenv(AcceptancePollEnv) //nolint:forbidigo // test-only build tag, read once at start
	if raw == "" {
		return
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		panic("brandlayer: " + AcceptancePollEnv + " must be a positive duration")
	}
	remoteFirstRetry, remoteInterval = d, d
	xlog.Warn("TEST BUILD: the branding layer poll interval is shortened by "+AcceptancePollEnv, "interval", d)
}
