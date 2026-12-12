// SPDX-License-Identifier: MIT

//go:build !mailtest

package main

import (
	"os"
	"strings"

	"github.com/mudler/LocalAI/addons/mail/internal/dial"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// dialOptions is the production policy: mail ports, the system roots, and
// private addresses only when the host allows them
// (contract.EgressAllowPrivateEnv, set from chats_egress_allow_private). The
// mailtest build tag swaps this file for one that lets an end-to-end test
// reach servers on loopback; a release is never built with that tag.
func dialOptions() dial.Options {
	v, _ := os.LookupEnv(contract.EgressAllowPrivateEnv) //nolint:forbidigo // host passes chats_egress_allow_private on the add-on process wire; it is the contract, not configuration
	v = strings.ToLower(strings.TrimSpace(v))
	return dial.Options{AllowPrivate: v == "1" || v == "true"}
}
