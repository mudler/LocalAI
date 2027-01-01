// SPDX-License-Identifier: MIT
package apps

import (
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func themeSnapshot(enabled bool) Snapshot {
	return Snapshot{AddonID: "winter-cabin", Installed: true, Enabled: enabled, Generation: 1, State: "stopped", Receipt: packages.PackageReceipt{
		Manifest: contract.Manifest{ID: "winter-cabin", Version: "1.0.0", Kind: contract.KindTheme, OS: "any", Arch: "any", Capabilities: contract.Capabilities{
			Theme: &contract.ThemeData{Schema: 1, Title: &contract.Localized{ByLanguage: map[string]string{"en": "Winter cabin", "it": "Baita"}},
				Roles: map[string]map[string]string{"dark": {"canvas": "#0d1520"}}}}}}}
}

// A theme has no process, so an enabled one is in effect; the list carries its
// colour data and its title, and a copy that shares no map with the manifest.
func TestThemeInTheAppsList(t *testing.T) {
	got := Build([]Snapshot{themeSnapshot(true)}, false)
	if len(got) != 1 || got[0].Theme == nil {
		t.Fatalf("an enabled theme is listed with its data: %+v", got)
	}
	if got[0].Theme.Roles["dark"]["canvas"] != "#0d1520" || got[0].Titles["it"] != "Baita" || got[0].Title != "Winter cabin" {
		t.Fatalf("data or title lost: %+v", got[0])
	}
	if got[0].State != "running" || got[0].HasUI {
		t.Fatalf("state %q, hasUI %v", got[0].State, got[0].HasUI)
	}
	got[0].Theme.Roles["dark"]["canvas"] = "#000000"
	s := themeSnapshot(true)
	again := Build([]Snapshot{s}, false)
	again[0].Theme.Roles["dark"]["canvas"] = "#000000"
	if s.Receipt.Manifest.Capabilities.Theme.Roles["dark"]["canvas"] != "#0d1520" {
		t.Fatal("the list shares a map with the manifest")
	}
}

func TestTurnedOffThemeIsForAdministratorsOnly(t *testing.T) {
	if got := Build([]Snapshot{themeSnapshot(false)}, false); len(got) != 0 {
		t.Fatalf("a user sees a turned-off theme: %+v", got)
	}
	if got := Build([]Snapshot{themeSnapshot(false)}, true); len(got) != 1 || got[0].State != "stopped" {
		t.Fatalf("an administrator sees it as stopped: %+v", got)
	}
}
