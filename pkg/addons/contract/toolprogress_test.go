// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"os"
	"testing"
)

func TestProgressRequiresExplicitLevel13Declaration(t *testing.T) {
	raw, err := os.ReadFile("../../../tests/addons/fixtures/contracts/search-progress.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	m.FeatureLevel = 12
	check := func() error {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParseManifest(raw)
		return err
	}
	if check() == nil {
		t.Fatal("accepted level 12 with progress")
	}
	m.Capabilities.ToolDefinitions[1].Progress = false
	if err := check(); err != nil {
		t.Fatalf("legacy read: %v", err)
	}
}
