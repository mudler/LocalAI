// SPDX-License-Identifier: MIT
package fgapi

import "testing"

func TestParseBase(t *testing.T) {
	ok := map[string]string{
		"https://git.example.org":        "https://git.example.org:443",
		"https://git.example.org/forge/": "https://git.example.org:443/forge",
		"https://git.example.org/api/v1": "https://git.example.org:443",
		"http://127.0.0.1:3000":          "http://127.0.0.1:3000",
		"http://192.168.1.5:3000":        "http://192.168.1.5:3000",
		"http://forgejo.lan":             "http://forgejo.lan:80",
		"HTTPS://Git.Example.org:8443/":  "https://git.example.org:8443",
	}
	for in, want := range ok {
		got, err := ParseBase(in)
		if err != nil || string(got) != want {
			t.Errorf("ParseBase(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "git.example.org", "ftp://x.org", "http://example.org", "http://8.8.8.8", "https://u:p@x.org", "https://x.org?a=b", "https://x.org#f", "https://x.org/../a", "https://0.0.0.0", "https://169.254.169.254"} {
		if _, err := ParseBase(in); err == nil {
			t.Errorf("ParseBase(%q) accepted", in)
		}
	}
}
