// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// themeManifest is a valid theme add-on as the JSON of manifest.json.
const themeManifest = `{
  "schemaVersion": 1, "id": "winter-cabin", "version": "1.0.0", "kind": "theme",
  "os": "any", "arch": "any", "featureLevel": 44,
  "host": {"min": 1, "max": 1}, "api": {"min": 2, "max": 2}, "protocol": {"min": 1, "max": 1}, "dataFormat": {"min": 1, "max": 1},
  "capabilities": {"theme": {"schema": 1, "title": {"en": "Winter cabin", "it": "Baita d'inverno"},
    "roles": {"dark": {"canvas": "#0d1520", "card": "#152131", "text": "#e6edf5", "muted": "#9fb0c3", "accent": "#7fb8ff", "on-accent": "#06111e", "inset": "#0a1119", "hover": "#1d2d42", "accent-text": "#a9cfff", "accent-wash": "#1a3050"}}}}
}`

func themeHost() HostCompatibility {
	return HostCompatibility{Host: 1, API: 2, Protocol: 1, DataFormat: 1, FeatureLevel: HostFeatureLevel, OS: "linux", Arch: "amd64"}
}

// editTheme parses themeManifest into a generic map, lets change edit it and
// returns the parse and validation error of the result.
func editTheme(t *testing.T, change func(m map[string]any)) (Manifest, error) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(themeManifest), &m); err != nil {
		t.Fatal(err)
	}
	change(m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	man, err := ParseManifest(raw)
	if err != nil {
		return man, err
	}
	return man, ValidateManifest(man, themeHost())
}

func capTheme(m map[string]any) map[string]any {
	return m["capabilities"].(map[string]any)["theme"].(map[string]any)
}

func darkRoles(m map[string]any) map[string]any {
	return capTheme(m)["roles"].(map[string]any)["dark"].(map[string]any)
}

func TestThemeManifestTable(t *testing.T) {
	cases := []struct {
		name   string
		change func(m map[string]any)
		want   string // "" accepts; otherwise a part of the refusal
	}{
		{"valid theme without an executable", func(m map[string]any) {}, ""},
		{"executable is refused", func(m map[string]any) { m["executable"] = "bin/theme" }, "no executable"},
		{"platform of a host is refused", func(m map[string]any) { m["os"] = "linux"; m["arch"] = "amd64" }, "platform"},
		{"unknown kind is refused", func(m map[string]any) { m["kind"] = "scene" }, "invalid manifest identity"},
		{"theme data without kind is refused", func(m map[string]any) { delete(m, "kind") }, "invalid manifest identity"},
		{"kind without theme data is refused", func(m map[string]any) { delete(m["capabilities"].(map[string]any), "theme") }, "declares capabilities.theme"},
		{"another capability is refused", func(m map[string]any) { m["capabilities"].(map[string]any)["service"] = true }, "no capability"},
		{"a tool is refused", func(m map[string]any) { m["capabilities"].(map[string]any)["tools"] = []string{"run"} }, "no capability"},
		{"launch mode is refused", func(m map[string]any) { m["launchMode"] = "always" }, "only its identity"},
		{"a lower feature level is refused", func(m map[string]any) { m["featureLevel"] = 43 }, "feature level"},
		{"no feature level is refused", func(m map[string]any) { delete(m, "featureLevel") }, "feature level"},
		{"schema 2 is refused", func(m map[string]any) { capTheme(m)["schema"] = 2 }, "schema"},
		{"no title is refused", func(m map[string]any) { delete(capTheme(m), "title") }, "title"},
		{"no roles are refused", func(m map[string]any) { capTheme(m)["roles"] = map[string]any{} }, "at least one mode"},
		{"unknown mode is refused", func(m map[string]any) { capTheme(m)["roles"].(map[string]any)["sepia"] = map[string]any{} }, "unknown mode"},
		{"missing required role is refused", func(m map[string]any) { delete(darkRoles(m), "accent") }, "must define the role accent"},
		{"unknown role is refused", func(m map[string]any) { darkRoles(m)["background-image"] = "#000000" }, "unknown role"},
		{"rgba() is refused", func(m map[string]any) { darkRoles(m)["card"] = "rgba(0,0,0,1)" }, "#rrggbb"},
		{"var() is refused", func(m map[string]any) { darkRoles(m)["card"] = "var(--x)" }, "#rrggbb"},
		{"url() is refused", func(m map[string]any) { darkRoles(m)["card"] = "url(http://x)" }, "#rrggbb"},
		{"short hex is refused", func(m map[string]any) { darkRoles(m)["card"] = "#fff" }, "#rrggbb"},
		{"upper-case hex is refused", func(m map[string]any) { darkRoles(m)["card"] = "#AABBCC" }, "#rrggbb"},
		{"a CSS breakout in a colour is refused", func(m map[string]any) { darkRoles(m)["card"] = "#152131;}body{display:none" }, "#rrggbb"},
		{"failing text pair is refused", func(m map[string]any) { darkRoles(m)["muted"] = "#1a2a3c" }, "muted on"},
		{"failing on-accent is refused", func(m map[string]any) { darkRoles(m)["on-accent"] = "#7fb8fe" }, "on-accent on accent"},
		{"text inherited from LocalAI on a light canvas is refused", func(m map[string]any) {
			darkRoles(m)["canvas"] = "#ffffff"
			darkRoles(m)["card"] = "#ffffff"
			darkRoles(m)["inset"] = "#ffffff"
			darkRoles(m)["hover"] = "#ffffff"
			delete(darkRoles(m), "text")
			darkRoles(m)["text"] = "#ffffff"
		}, "text on"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := editTheme(t, c.change)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("want accepted, got %v", err)
			case c.want != "" && err == nil:
				t.Fatalf("want a refusal with %q, got none", c.want)
			case c.want != "" && !strings.Contains(err.Error(), c.want):
				t.Fatalf("want a refusal with %q, got %q", c.want, err)
			}
		})
	}
}

func TestThemeRefusedByOlderHost(t *testing.T) {
	m, err := editTheme(t, func(m map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	h := themeHost()
	h.FeatureLevel = ThemeFeatureLevel - 1
	if e := ValidateManifest(m, h); e == nil || e.Error() != "needs a newer LocalAI" {
		t.Fatalf("an older host must refuse with the plain reason, got %v", e)
	}
}

func TestThemeHostLevel(t *testing.T) {
	if HostFeatureLevel < ThemeFeatureLevel {
		t.Fatalf("the host level %d is below the theme level %d", HostFeatureLevel, ThemeFeatureLevel)
	}
}

func TestThemeResolveKeepsLocalAIForTheRest(t *testing.T) {
	m, err := editTheme(t, func(m map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	got := m.Capabilities.Theme.Resolve("dark")
	if got["canvas"] != "#0d1520" {
		t.Fatalf("canvas: %q", got["canvas"])
	}
	if got["ok"] != Rules().Base["dark"]["ok"] {
		t.Fatalf("a role the theme leaves out keeps LocalAI: %q", got["ok"])
	}
	if len(m.Capabilities.Theme.Roles["light"]) != 0 {
		t.Fatal("a mode the theme leaves out stays empty, so the host shows LocalAI")
	}
}

func TestThemeRulesAreSelfConsistent(t *testing.T) {
	r := Rules()
	for _, mode := range ThemeModes {
		for _, role := range r.Roles {
			if !themeHex.MatchString(r.Base[mode][role]) {
				t.Errorf("base %s %s is not a colour: %q", mode, role, r.Base[mode][role])
			}
		}
		// The LocalAI palette itself passes the text rules it gives themes.
		for _, p := range r.TextPairs {
			if c := contrast(r.Base[mode][p[0]], r.Base[mode][p[1]]); c < r.MinTextContrast {
				t.Errorf("base %s %s on %s: %.2f", mode, p[0], p[1], c)
			}
		}
	}
	for _, role := range r.Required {
		found := false
		for _, n := range r.Roles {
			found = found || n == role
		}
		if !found {
			t.Errorf("required role %s is not a role", role)
		}
	}
}

func TestContrastKnownValues(t *testing.T) {
	if c := contrast("#000000", "#ffffff"); c < 20.9 || c > 21.1 {
		t.Fatalf("black on white: %f", c)
	}
	if c := contrast("#777777", "#777777"); c != 1 {
		t.Fatalf("same colour: %f", c)
	}
}

// The sample theme of the fixtures is a valid theme add-on: what the docs show
// and scripts/addons/theme-zip.mjs packs.
func TestThemeFixtureIsValid(t *testing.T) {
	raw, err := os.ReadFile("../../../tests/addons/fixtures/themes/winter-cabin/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateManifest(m, themeHost()); err != nil {
		t.Fatal(err)
	}
	if !m.IsTheme() || m.Capabilities.Theme.Title.ByLanguage["it"] == "" {
		t.Fatalf("unexpected fixture: %+v", m.Capabilities.Theme.Title)
	}
	if len(m.Capabilities.Theme.Roles["dark"]) == 0 || len(m.Capabilities.Theme.Roles["light"]) == 0 {
		t.Fatal("the sample defines both modes")
	}
}
