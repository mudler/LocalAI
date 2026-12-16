// SPDX-License-Identifier: MIT
package config

import (
	"strings"
	"testing"
)

func TestPreinstallCallerPolicy(t *testing.T) {
	const doc = `{"schemaVersion":1,"trustedRoot":"/trust","addons":[{"id":"fixture","bundle":"/fixture","library":{"id":"fixture","url":"oci://registry.example/lib:1","issuer":"https://issuer.example",POLICY}}]}`
	for _, tc := range []struct {
		policy string
		valid  bool
	}{
		{`"identityRegex":"^builder@v[0-9]+$","sourceRepository":"https://code.invalid/o/r"`, true},
		{`"identityRegex":"^builder@v[0-9]+$"`, false},
		{`"identityRegex":"builder","sourceRepository":"https://code.invalid/o/r"`, false},
		{`"identity":"builder","identityRegex":"^builder$","sourceRepository":"https://code.invalid/o/r"`, false},
	} {
		_, err := parseAddonPreinstall([]byte(strings.Replace(doc, "POLICY", tc.policy, 1)))
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.policy, err)
		}
	}
}
