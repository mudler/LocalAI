package nibharness

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// schemasOfStudioBuiltinsWithoutRequired mirrors, verbatim, the built-in
// tool schemas that do not declare "required" (savedagents.go,
// collections.go, changetools.go, triggertools.go, looptools.go,
// waitagents.go, pageerrors.go). Providers that validate tool schemas
// against a metaschema reject the whole request when any tool schema is
// missing "required", so every object schema served by the harness must
// carry the key.
var schemasOfStudioBuiltinsWithoutRequired = map[string]string{
	"list_agents":      `{"type":"object","properties":{}}`,
	"list_collections": `{"type":"object","properties":{}}`,
	"revert_change":    `{"type":"object","properties":{"id":{"type":"string","description":"The id of an applied proposal."}}}`,
	"list_triggers":    `{"type":"object","properties":{"ref":{"type":"string","description":"The ref of one trigger, from an earlier list_triggers; only that trigger is listed."},"include_prompt":{"type":"boolean","description":"With ref: also return the prompt, the schedule text and the plan of that one trigger."}}}`,
	"update_trigger":   `{"type":"object","properties":{"ref":{"type":"string"},"name":{"type":"string"}},"additionalProperties":false}`,
	"loop_done":        `{"type":"object","properties":{"summary":{"type":"string","maxLength":300,"description":"One short sentence about what the loop did."}}}`,
	"wait_agents":      `{"type":"object","properties":{"ids":{"type":"array","items":{"type":"string"},"description":"Ids of the sub-agents. Omit for all that run now."},"mode":{"type":"string","enum":["all","any_failed_or_all"],"description":"all (default) or any_failed_or_all."},"timeout":{"type":"string","description":"How long to wait at most."}}}`,
	"page_errors":      `{"type":"object","properties":{"name":{"type":"string","description":"The folder name of the page, for example reading-tracker."}}}`,
}

// expectRequiredPresent walks the subschemas of an object schema and checks
// that each object schema declares a required array. It follows the
// properties map by value, because its keys are property names.
func expectRequiredPresent(schema map[string]any, path string) {
	if _, hasProps := schema["properties"]; hasProps || schema["type"] == "object" {
		Expect(schema["required"]).To(BeAssignableToTypeOf([]any{}),
			"%s: object schema lacks a required array: %v", path, schema)
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, sub := range props {
			if child, ok := sub.(map[string]any); ok {
				expectRequiredPresent(child, path+".properties."+name)
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		expectRequiredPresent(items, path+".items")
	}
}

var _ = Describe("tool server", func() {
	// Before the fix the served schemas omitted "required", and strict
	// providers rejected the whole request with "On schema['required']: None".
	It("serves every object schema with a required array", func() {
		var tools []session.Tool
		for name, schema := range schemasOfStudioBuiltinsWithoutRequired {
			tools = append(tools, session.Tool{
				Name:        name,
				Description: "test tool " + name,
				Schema:      json.RawMessage(schema),
				Run:         func(context.Context, json.RawMessage) (string, error) { return "ok", nil },
			})
		}

		srv, transport, err := newToolServer(tools, nil, nil, &repeatGuard{})
		Expect(err).NotTo(HaveOccurred())

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		srv.start(ctx)
		DeferCleanup(srv.stop)

		client := mcp.NewClient(&mcp.Implementation{Name: "required-check", Version: "v0"}, nil)
		cs, err := client.Connect(ctx, transport, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cs.Close)

		res, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Tools).To(HaveLen(len(tools)))
		for _, tool := range res.Tools {
			raw, err := json.Marshal(tool.InputSchema)
			Expect(err).NotTo(HaveOccurred(), tool.Name)
			var schema map[string]any
			Expect(json.Unmarshal(raw, &schema)).To(Succeed(), tool.Name)
			expectRequiredPresent(schema, tool.Name)
		}
	})
})
