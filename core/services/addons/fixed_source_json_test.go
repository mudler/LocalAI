// SPDX-License-Identifier: MIT
package addons

import "testing"

func TestFixedSourceJSON(t *testing.T) {
	const approved = `[{"repository":"registry.invalid/team/a","label":"My catalog"}]`
	for _, tc := range []struct {
		name, stored string
		want         bool
	}{
		{"indentation", "[\n  {\"repository\": \"registry.invalid/team/a\", \"label\": \"My catalog\"}\n]", true},
		{"changed repository", `[{"repository":"registry.invalid/team/b","label":"My catalog"}]`, false},
		{"whitespace inside string", `[{"repository":"registry.invalid/team/a","label":"Mycatalog"}]`, false},
		{"invalid", `[`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameFixedSourceJSON([]byte(tc.stored), []byte(approved)); got != tc.want {
				t.Fatalf("match = %t; want %t", got, tc.want)
			}
		})
	}
}
