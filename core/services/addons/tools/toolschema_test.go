// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type optionsBackend struct {
	*fake
	options contract.Result
	calls   []contract.Request
}

func (b *optionsBackend) Dispatch(_ context.Context, _ contract.Actor, r contract.Request) (contract.Result, error) {
	b.calls = append(b.calls, r)
	if string(r.Arguments) == `{"tool":"search-options"}` {
		return b.options, nil
	}
	return contract.Result{Payload: json.RawMessage(`{"ok":true,"output":"ok"}`)}, nil
}

var _ = Describe("The optional search objective property", func() {
	ctx := context.Background()
	baseSearch := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`)
	baseFetch := json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`)
	webApp := func() apps.App {
		return apps.App{ID: "web", Generation: 1, Enabled: true, State: "running", Tools: []string{"search", "fetch", "search-options"},
			ToolDefinitions: []contract.ToolDefinition{
				{Name: "search", Kind: contract.ToolKindRead, Description: "Search.", Shadows: "web_search", InputSchema: baseSearch},
				{Name: "fetch", Kind: contract.ToolKindRead, Description: "Fetch.", Shadows: "web_fetch", InputSchema: baseFetch},
				{Name: "search-options", Kind: contract.ToolKindRead, UIOnly: true, Description: "Options.", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)},
			}}
	}
	supported := contract.Result{Payload: json.RawMessage(`{"ok":true,"objective":true}`)}
	failed := contract.Result{Payload: json.RawMessage(`{"ok":false,"error":"unavailable"}`)}

	It("adds only objective to the read web_search schema, reads options once per discovery, and leaves fetch alone", func() {
		app := webApp()
		b := &optionsBackend{fake: &fake{list: apps.List{Apps: []apps.App{app}}}, options: supported}
		defs, err := tools.NewChatToolAdapter(b).Discover(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		Expect(defs).To(HaveLen(2))
		byTool := map[string]tools.ToolDefinition{}
		for _, d := range defs {
			byTool[d.Tool] = d
		}
		Expect(byTool["search"].Parameters["properties"]).To(HaveKey("objective"))
		Expect(byTool["fetch"].Parameters["properties"]).NotTo(HaveKey("objective"))
		Expect(b.calls).To(HaveLen(1))
		Expect(b.calls[0].Action).To(Equal("read"))
		Expect(string(app.ToolDefinitions[0].InputSchema)).NotTo(ContainSubstring("objective"), "manifest schema is not mutated")

		b.options = contract.Result{Payload: json.RawMessage(`{"ok":true,"objective":false}`)}
		defs, err = tools.NewChatToolAdapter(b).Discover(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		for _, d := range defs {
			Expect(d.Parameters["properties"]).NotTo(HaveKey("objective"), d.Tool)
		}

		b.options = failed
		defs, err = tools.NewChatToolAdapter(b).Discover(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		for _, d := range defs {
			Expect(d.Parameters["properties"]).NotTo(HaveKey("objective"), d.Tool)
		}
	})

	It("asks the reader before a search execution but not for fetch", func() {
		b := &optionsBackend{fake: &fake{list: apps.List{Apps: []apps.App{webApp()}}}, options: supported}
		_, err := tools.NewChatToolAdapter(b).Execute(ctx, member, tools.ToolName("web", "fetch"), json.RawMessage(`{"url":"https://example.com/"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.calls).To(HaveLen(1), "fetch does not ask for search options")
		Expect(string(b.calls[0].Arguments)).To(ContainSubstring(`"tool":"fetch"`))

		b.calls = nil
		_, err = tools.NewChatToolAdapter(b).Execute(ctx, member, tools.ToolName("web", "search"), json.RawMessage(`{"query":"localai","objective":"find docs"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.calls).To(HaveLen(2))
		Expect(string(b.calls[0].Arguments)).To(Equal(`{"tool":"search-options"}`))
		Expect(string(b.calls[1].Arguments)).To(ContainSubstring(`"tool":"search"`))

		b.calls = nil
		b.options = failed
		_, err = tools.NewChatToolAdapter(b).Execute(ctx, member, tools.ToolName("web", "search"), json.RawMessage(`{"query":"localai","objective":"find docs"}`))
		Expect(err).To(MatchError(tools.ErrInvalidArguments))
		Expect(b.calls).To(HaveLen(1), "a failed signal leaves objective outside the schema")
	})
})
