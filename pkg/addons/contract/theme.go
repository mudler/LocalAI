// SPDX-License-Identifier: MIT
package contract

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"sync"
)

// ThemeFeatureLevel is the feature level of the theme add-on: a package of
// kind "theme" that has no executable and carries colour data for the web UI
// (capabilities.theme). A host below this level refuses the install with the
// plain feature-level reason, instead of showing a half-applied theme.
const ThemeFeatureLevel uint64 = 44

// KindTheme is the value of Manifest.Kind for a theme add-on.
const KindTheme = "theme"

// ThemeSchemaVersion is the version of the theme data.
const ThemeSchemaVersion = 1

// ThemePlatform is the os and arch of a theme package. A theme is data, so one
// file fits every host.
const ThemePlatform = "any"

// MaxThemeChars bounds the title and the description of a theme.
const MaxThemeChars = 200

// ThemeRules are the rules of theme data. The file is the one source: the Go
// validator reads it and the web UI keeps a copy that a test holds equal, so
// the server and the browser refuse the same themes.
//
//go:embed theme_rules.json
var themeRulesJSON []byte

// ThemeRules is the decoded theme_rules.json.
type ThemeRules struct {
	Schema          int                          `json:"schema"`
	MinTextContrast float64                      `json:"minTextContrast"`
	Required        []string                     `json:"required"`
	Roles           []string                     `json:"roles"`
	TextPairs       [][2]string                  `json:"textPairs"`
	Base            map[string]map[string]string `json:"base"`
}

var (
	themeRulesOnce sync.Once
	themeRules     ThemeRules
)

// Rules returns the theme rules of this host.
func Rules() ThemeRules {
	themeRulesOnce.Do(func() {
		if err := json.Unmarshal(themeRulesJSON, &themeRules); err != nil {
			panic("theme_rules.json: " + err.Error())
		}
	})
	return themeRules
}

// ThemeModes are the modes a theme may define colours for.
var ThemeModes = []string{"light", "dark"}

// ThemeData is capabilities.theme: the colours a theme sets.
// Roles are the --dk-* colour roles of the host by name, without the prefix,
// as #rrggbb. A role the theme leaves out keeps the LocalAI colour of that
// mode; a mode the theme leaves out keeps LocalAI for that mode. There is no
// CSS, no url() and no script in this data.
type ThemeData struct {
	Schema      int                          `json:"schema"`
	Title       *Localized                   `json:"title"`
	Description *Localized                   `json:"description,omitempty"`
	Roles       map[string]map[string]string `json:"roles"`
}

var themeHex = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// Clone returns a copy that shares nothing with t.
func (t ThemeData) Clone() *ThemeData {
	c := t
	c.Roles = make(map[string]map[string]string, len(t.Roles))
	for mode, roles := range t.Roles {
		c.Roles[mode] = maps.Clone(roles)
	}
	return &c
}

// IsTheme reports whether the manifest is a theme add-on.
func (m Manifest) IsTheme() bool { return m.Kind == KindTheme }

// contrast is the WCAG ratio of two #rrggbb colours.
func contrast(a, b string) float64 {
	hi, lo := luminance(a), luminance(b)
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func luminance(hex string) float64 {
	var ch [3]float64
	for i := range ch {
		var v int
		_, _ = fmt.Sscanf(hex[1+2*i:3+2*i], "%02x", &v)
		s := float64(v) / 255
		if s <= 0.04045 {
			ch[i] = s / 12.92
		} else {
			ch[i] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*ch[0] + 0.7152*ch[1] + 0.0722*ch[2]
}

// Resolve returns the colours of one mode: the LocalAI roles with the ones of
// the theme on top. The mode must be defined by the theme.
func (t ThemeData) Resolve(mode string) map[string]string {
	out := map[string]string{}
	for k, v := range Rules().Base[mode] {
		out[k] = v
	}
	for k, v := range t.Roles[mode] {
		out[k] = v
	}
	return out
}

// Validate checks the theme data: the schema, the role names, the colour
// grammar, and the contrast of every text pair of the resolved colours. The
// reason names the role or the pair, so an author can fix it.
func (t ThemeData) Validate() error {
	rules := Rules()
	if t.Schema != ThemeSchemaVersion {
		return fmt.Errorf("theme: schema must be %d", ThemeSchemaVersion)
	}
	if t.Title == nil || !t.Title.valid(MaxThemeChars) {
		return fmt.Errorf("theme: invalid title")
	}
	if t.Description != nil && !t.Description.valid(MaxThemeChars) {
		return fmt.Errorf("theme: invalid description")
	}
	if len(t.Roles) == 0 {
		return fmt.Errorf("theme: define the roles of at least one mode")
	}
	modes := make([]string, 0, len(t.Roles))
	for mode := range t.Roles {
		modes = append(modes, mode)
	}
	sort.Strings(modes)
	for _, mode := range modes {
		roles := t.Roles[mode]
		if !slices.Contains(ThemeModes, mode) {
			return fmt.Errorf("theme: unknown mode %q", mode)
		}
		for _, r := range rules.Required {
			if _, ok := roles[r]; !ok {
				return fmt.Errorf("theme: mode %s must define the role %s", mode, r)
			}
		}
		names := make([]string, 0, len(roles))
		for r := range roles {
			names = append(names, r)
		}
		sort.Strings(names)
		for _, r := range names {
			if !slices.Contains(rules.Roles, r) {
				return fmt.Errorf("theme: mode %s: unknown role %q", mode, r)
			}
			if !themeHex.MatchString(roles[r]) {
				return fmt.Errorf("theme: mode %s: role %s must be a lower-case #rrggbb colour", mode, r)
			}
		}
		resolved := t.Resolve(mode)
		for _, p := range rules.TextPairs {
			if c := contrast(resolved[p[0]], resolved[p[1]]); c < rules.MinTextContrast {
				return fmt.Errorf("theme: mode %s: %s on %s has a contrast of %.2f, below %.1f", mode, p[0], p[1], c, rules.MinTextContrast)
			}
		}
	}
	return nil
}

// validateTheme checks the shape of a theme add-on: kind, no executable, a
// host-independent platform, theme data and nothing else.
func (m Manifest) validateTheme() error {
	t := m.Capabilities.Theme
	if !m.IsTheme() {
		if m.Kind != "" || t != nil {
			return fmt.Errorf("capabilities.theme needs kind %q, and kind %q is the only kind", KindTheme, KindTheme)
		}
		return nil
	}
	if t == nil {
		return fmt.Errorf("a theme add-on declares capabilities.theme")
	}
	if m.Executable != "" || m.OS != ThemePlatform || m.Arch != ThemePlatform {
		return fmt.Errorf("a theme add-on has no executable and the platform %q", ThemePlatform)
	}
	if m.OSSettings != nil || m.LaunchMode != "" || m.LibrarySources != nil || m.Data != nil || m.Setup != nil || m.I18n != nil {
		return fmt.Errorf("a theme add-on declares only its identity and capabilities.theme")
	}
	c := m.Capabilities
	c.Theme = nil
	if !reflect.DeepEqual(c, Capabilities{}) {
		return fmt.Errorf("a theme add-on has no capability but capabilities.theme")
	}
	return t.Validate()
}
