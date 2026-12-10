// SPDX-License-Identifier: MIT
package localaitools

import (
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("set_node_storage_limits", func() {
	It("passes a null field on as a removal, and refuses what it cannot read", func() {
		fc := &fakeClient{}
		ctx, sess, done := connectInMemory(fc, Options{})
		defer done()

		res := callTool(ctx, sess, ToolSetNodeStorageLimits, map[string]any{"node_id": "n1",
			"models": map[string]any{"enabled": false, "ttl": nil}})
		Expect(res.IsError).To(BeFalse(), resultText(res))
		req := fc.recorded()[0].args.(SetNodeStorageLimitsRequest)
		Expect(*req.Models.Enabled).To(BeFalse())
		Expect(req.Models.Clear).To(Equal([]string{"ttl"}))
		// The HTTP client sends the request on with the null in place.
		Expect(json.Marshal(req.Models)).To(MatchJSON(`{"enabled":false,"ttl":null}`))

		for _, args := range []map[string]any{
			{"node_id": "n1", "models": map[string]any{"enable": true}},
			{"node_id": "n1", "reset": true, "models": map[string]any{"enabled": false}},
		} {
			refused, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: ToolSetNodeStorageLimits, Arguments: args})
			Expect(err != nil || refused.IsError).To(BeTrue(), "%v", args)
		}
		Expect(fc.recorded()).To(HaveLen(1))
	})
})
