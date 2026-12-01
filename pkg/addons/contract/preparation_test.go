// SPDX-License-Identifier: MIT
package contract

import (
	"errors"
	"os"
	"testing"
)

func TestOptionalResourcePreparationCompatibility(t *testing.T) {
	raw, err := os.ReadFile("../../../tests/addons/fixtures/contracts/search-preparation.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	h := compatible()
	h.FeatureLevel = 12
	var level *FeatureLevelRefusal
	if !errors.As(ValidateManifest(m, h), &level) || level.Need != 13 {
		t.Fatal("an older host must refuse a manifest using preparation")
	}
	h.FeatureLevel = 13
	if err := ValidateManifest(m, h); err != nil {
		t.Fatal(err)
	}
	m.FeatureLevel = 12
	if ValidateManifest(m, h) == nil {
		t.Fatal("preparation must declare its feature level")
	}
	m.FeatureLevel = 13
	d := &m.Capabilities.ToolDefinitions[0]
	d.UIOnly = false
	if ValidateManifest(m, h) == nil {
		t.Fatal("model-visible preparation")
	}
	d.UIOnly = true
	d.Preparation.Keys = []string{"products", "products"}
	if ValidateManifest(m, h) == nil {
		t.Fatal("duplicate keys")
	}
	d.Preparation = nil
	d.UIOnly = false
	m.FeatureLevel = 0
	if err := ValidateManifest(m, h); err != nil {
		t.Fatalf("legacy action without preparation: %v", err)
	}
	if _, ok := PreparationFor(m.Capabilities.ToolDefinitions, "search-index"); ok {
		t.Fatal("an undeclared capability was inferred")
	}
}
