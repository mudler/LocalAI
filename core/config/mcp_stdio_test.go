package config_test

import (
	"github.com/mudler/LocalAI/core/config"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// mcp_stdio says who may save and start a stdio MCP server, which runs a
// command on this machine.
var _ = Describe("mcp_stdio", func() {
	It("is admin with accounts and on without, when it is empty", func() {
		plain := config.NewApplicationConfig()
		Expect(plain.EffectiveMCPStdio()).To(Equal(config.MCPStdioOn))
		Expect(plain.MCPStdioError()).To(Succeed())

		accounts := config.NewApplicationConfig(config.WithAuthEnabled(true))
		Expect(accounts.EffectiveMCPStdio()).To(Equal(config.MCPStdioAdmin))
		Expect(accounts.MCPStdioError()).To(Succeed())
	})

	It("refuses every stdio server when it is off, with or without accounts", func() {
		for _, o := range []*config.ApplicationConfig{
			config.NewApplicationConfig(config.WithMCPStdio("off")),
			config.NewApplicationConfig(config.WithMCPStdio("off"), config.WithAuthEnabled(true)),
		} {
			Expect(o.EffectiveMCPStdio()).To(Equal(config.MCPStdioOff))
			Expect(o.MCPStdioError()).To(MatchError(ContainSubstring("mcp_stdio is off")))
		}
	})

	It("takes a change at run time and round-trips through the runtime settings", func() {
		o := config.NewApplicationConfig()
		mode := "off"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{MCPStdio: &mode})
		Expect(o.MCPStdioError()).To(HaveOccurred())
		Expect(*o.ToRuntimeSettings().MCPStdio).To(Equal("off"))
		mode = "admin"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{MCPStdio: &mode})
		Expect(o.MCPStdioError()).To(Succeed())
	})

	It("accepts only off, admin, on and empty", func() {
		for _, v := range []string{"", "off", "admin", "on"} {
			Expect(config.ValidMCPStdio(v)).To(BeTrue(), v)
		}
		Expect(config.ValidMCPStdio("ask")).To(BeFalse())
		Expect(config.ValidMCPStdio("always")).To(BeFalse())
	})

	It("finds a stdio server in a model config and in an alias profile, not a remote one", func() {
		stdio := "mcpServers:\n  tool:\n    command: echo\n    args: [hi]\n"
		remote := "mcpServers:\n  site:\n    url: https://example.com/mcp\n"
		Expect((&config.ModelConfig{MCP: config.MCPConfig{Stdio: stdio}}).DefinesStdioMCP()).To(BeTrue())
		Expect((&config.ModelConfig{MCP: config.MCPConfig{Servers: remote}}).DefinesStdioMCP()).To(BeFalse())
		Expect((&config.ModelConfig{Profile: config.ProfileConfig{MCP: config.MCPConfig{Stdio: stdio}}}).DefinesStdioMCP()).To(BeTrue())
		Expect((&config.ModelConfig{}).DefinesStdioMCP()).To(BeFalse())
	})
})
