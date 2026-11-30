// SPDX-License-Identifier: MIT
package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

func TestSearchIndexStartupHint(t *testing.T) {
	raw, err := os.ReadFile("../../../../tests/addons/fixtures/contracts/search-preparation.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := contract.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := "products"
	store, err := hostsettings.Open(filepath.Join(t.TempDir(), "owner.json"), &hostsettings.Migration{Mode: hostsettings.Standalone, Source: "owner", Version: "1", Candidates: []hostsettings.Policy{{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := Config{Preparation: store.PreparationHint}
	if cfg.preparationHints(ctx, m) != nil {
		t.Fatal("manifest alone must not schedule work")
	}
	entries := []hostsettings.PreparationDefault{{Addon: m.ID, Kind: "search-index", Key: key}}
	patch := hostsettings.Patch{PreparationDefaults: &entries}
	if _, err = store.Update(ctx, patch, 1, "opt-in"); err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(Startup{Preparation: cfg.preparationHints(ctx, m)})
	if err != nil {
		t.Fatal(err)
	}
	var guest protocol.Startup
	if err = json.Unmarshal(raw, &guest); err != nil {
		t.Fatal(err)
	}
	if len(guest.Preparation) != 1 || guest.Preparation[0].Default != key || guest.Preparation[0].Kind != "search-index" {
		t.Fatalf("startup: %+v", guest.Preparation)
	}
	entries[0].Key = "unknown"
	if _, err = store.Update(ctx, patch, 2, "change-default"); err != nil {
		t.Fatal(err)
	}
	if cfg.preparationHints(ctx, m) != nil {
		t.Fatal("undeclared startup key")
	}
	if (Config{}).preparationHints(ctx, m) != nil {
		t.Fatal("no owner decision must mean no hint")
	}
	if cfg.preparationHints(ctx, contract.Manifest{}) != nil {
		t.Fatal("legacy manifest received a hint")
	}
}
