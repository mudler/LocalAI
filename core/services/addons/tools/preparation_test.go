// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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

var _ = Describe("preparation of a custom profile image", func() {
	It("takes the custom key of the call", func() {
		def := contract.ToolDefinition{
			Name: "prepare-profile", Kind: contract.ToolKindAction, UIOnly: true, Description: "Prepare an image.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string","maxLength":32}},"required":["key"],"additionalProperties":false}`),
			Preparation: &contract.ResourcePreparation{Kind: sandboxpolicy.ImageResources, Keys: []string{"base"}},
		}
		other := def
		other.Name = "build-index"
		other.Preparation = &contract.ResourcePreparation{Kind: "search-index", Keys: []string{"products"}}
		app := apps.App{ID: "runner", Generation: 1, Enabled: true, State: "running", Tools: []string{def.Name, other.Name}, ToolDefinitions: []contract.ToolDefinition{def, other}}
		f := &bindingFake{actFake: &actFake{fake: &fake{list: apps.List{Apps: []apps.App{app}}}}}
		a := tools.NewChatToolAdapter(f)
		chat := tools.NewChatCall("bob", "conv1")
		custom := &contract.CustomProfiles{Live: []string{"golang"}, Selected: &contract.ImageProfile{ID: "golang", Image: "r.example/go@sha256:" + strings.Repeat("a", 64)}}
		ctx := contract.WithExecutionCall(context.Background(), contract.ExecutionCall{Custom: custom})

		for name, err := range map[string]error{
			"without the context": a.PrepareResource(context.Background(), member, chat, app.ID, sandboxpolicy.ImageResources, "golang"),
			"another key":         a.PrepareResource(ctx, member, chat, app.ID, sandboxpolicy.ImageResources, "rust"),
			"another kind":        a.PrepareResource(ctx, member, chat, app.ID, "search-index", "golang"),
		} {
			Expect(errors.Is(err, tools.ErrInvalidArguments)).To(BeTrue(), "%s: %v", name, err)
		}
		Expect(f.acts).To(BeEmpty(), "a refused preparation reached the add-on")
		Expect(a.PrepareResource(ctx, member, chat, app.ID, sandboxpolicy.ImageResources, "golang")).To(Succeed())
		empty := contract.WithExecutionCall(context.Background(), contract.ExecutionCall{Custom: &contract.CustomProfiles{Live: []string{}}})
		Expect(a.PrepareResource(empty, member, chat, app.ID, sandboxpolicy.ImageResources, "base")).To(Succeed())
		var body struct {
			Key       string                  `json:"key"`
			Execution *contract.ExecutionCall `json:"execution"`
		}
		Expect(json.Unmarshal(f.acts[0].Request.Arguments, &body)).To(Succeed())
		Expect(body.Key).To(Equal("golang"), "%s", f.acts[0].Request.Arguments)
		Expect(body.Execution).ToNot(BeNil(), "%s", f.acts[0].Request.Arguments)
		Expect(body.Execution.Custom.Selected.ID).To(Equal("golang"))
		// An empty live list must stay on the wire: it tells the add-on to drop all.
		Expect(string(f.acts[1].Request.Arguments)).To(ContainSubstring(`"custom":{"live":[]}`))
	})
})
