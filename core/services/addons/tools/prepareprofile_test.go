// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestPreparationUsesOnlyHostOnlyAction(t *testing.T) {
	ctx := context.Background()
	app := sandboxApp()
	app.ToolDefinitions[0].Shadows = "bash"
	app.ToolDefinitions[0].Execution = &contract.ExecutionDescriptor{Class: contract.ExecutionClassCommands, Profiles: []contract.ExecutionProfile{{ID: "base"}, {ID: "media"}}}
	name := contract.PrepareProfileTool
	app.Tools = append(app.Tools, name)
	app.ToolDefinitions = append(app.ToolDefinitions, contract.ToolDefinition{Name: name, Kind: "action", Description: "Prepare the image.", UIOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"profile":{"type":"string"}},"required":["profile"],"additionalProperties":false}`)})
	f := &bindingFake{actFake: &actFake{fake: &fake{list: apps.List{Apps: []apps.App{app}}}}}
	a := tools.NewChatToolAdapter(f)
	chat := tools.NewChatCall("bob", "conv1")
	if _, err := a.ExecuteChat(ctx, member, chat, tools.ToolName("sandbox", name), args(`{"profile":"media"}`)); !errors.Is(err, tools.ErrUnknownTool) {
		t.Fatalf("model call: %v", err)
	}
	if err := a.PrepareProfile(ctx, member, chat, "sandbox", "media"); err != nil {
		t.Fatal(err)
	}
	if len(f.acts) != 1 {
		t.Fatal("not a single owner action")
	}
	r := f.acts[0].Request
	var body map[string]string
	if json.Unmarshal(r.Arguments, &body) != nil || body["tool"] != name || body["profile"] != "media" || r.Generation != app.Generation || f.bindings[0].ChatID != "conv1" {
		t.Fatalf("wrong preparation request: %+v", r)
	}
	app.ToolDefinitions[len(app.ToolDefinitions)-1].UIOnly = false
	if err := a.PrepareProfile(ctx, member, chat, "sandbox", "media"); !errors.Is(err, tools.ErrUnknownTool) || len(f.acts) != 1 {
		t.Fatalf("model-visible preparation was not refused: %v", err)
	}
}
