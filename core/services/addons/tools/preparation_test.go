// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestSearchIndexPreparationUsesOnlyDeclaredAction(t *testing.T) {
	ctx := context.Background()
	raw, err := os.ReadFile("../../../../tests/addons/fixtures/contracts/search-preparation.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := contract.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	app := apps.App{ID: m.ID, Generation: 1, Enabled: true, State: "running", Tools: m.Capabilities.Tools, ToolDefinitions: m.Capabilities.ToolDefinitions}
	name := "build-index"
	f := &bindingFake{actFake: &actFake{fake: &fake{list: apps.List{Apps: []apps.App{app}}}}}
	a := tools.NewChatToolAdapter(f)
	chat := tools.NewChatCall("bob", "conv1")
	if _, err := a.ExecuteChat(ctx, member, chat, tools.ToolName(app.ID, name), args(`{"key":"products"}`)); !errors.Is(err, tools.ErrUnknownTool) {
		t.Fatalf("model call: %v", err)
	}
	if err := a.PrepareResource(ctx, member, chat, app.ID, "search-index", "products"); err != nil {
		t.Fatal(err)
	}
	if len(f.acts) != 1 {
		t.Fatal("not a single owner action")
	}
	r := f.acts[0].Request
	var body map[string]string
	if json.Unmarshal(r.Arguments, &body) != nil || body["tool"] != name || body["key"] != "products" || r.Generation != app.Generation || f.bindings[0].ChatID != "conv1" {
		t.Fatalf("wrong preparation request: %+v", r)
	}
	if err := a.PrepareResource(ctx, member, chat, app.ID, "search-index", "private"); !errors.Is(err, tools.ErrInvalidArguments) {
		t.Fatalf("undeclared resource: %v", err)
	}
	app.ToolDefinitions[0].Preparation = nil // a legacy provider: a matching tool name alone grants nothing
	if err := a.PrepareResource(ctx, member, chat, app.ID, "search-index", "products"); !errors.Is(err, tools.ErrUnknownTool) || len(f.acts) != 1 {
		t.Fatalf("undeclared preparation was not refused: %v", err)
	}
}
