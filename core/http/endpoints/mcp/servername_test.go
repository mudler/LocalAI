package mcp

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"
)

var _ = Describe("the server of an MCP tool", func() {
	It("is the one that a call of the tool goes to, in one process and in a cluster", func() {
		local := &LocalToolExecutor{tools: []MCPToolInfo{{ServerName: "crm", ToolName: "lookup"}, {ServerName: "mail", ToolName: "lookup"}}}
		remote := &DistributedToolExecutor{toolDefs: []mcpRemote.MCPToolDef{{ServerName: "docs", ToolName: "search"}}}
		var _, _ ServerNamer = local, remote
		Expect(local.ServerOf("lookup")).To(Equal("crm"))
		Expect(local.ServerOf("other")).To(BeEmpty())
		Expect(remote.ServerOf("search")).To(Equal("docs"))
		Expect(remote.ServerOf("lookup")).To(BeEmpty())
	})
})
