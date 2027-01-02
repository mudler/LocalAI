package mcp

import (
	"errors"

	"github.com/mudler/LocalAI/core/config"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the stdio policy", func() {
	none := config.MCPGenericConfig[config.MCPRemoteServers]{}
	refuse := errors.New("stdio MCP servers are turned off on this server (mcp_stdio is off)")

	AfterEach(func() { SetStdioPolicy(nil) })

	It("starts a stdio server when no policy is set", func() {
		name := "policy-none"
		DeferCleanup(func() { CloseMCPSessions(name) })
		sessions, err := NamedSessionsFromMCPConfig(name, none, helperServer("healthy"), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessions).To(HaveLen(1))
		Expect(sessions[0].Session).NotTo(BeNil())
	})

	It("does not start a named stdio server the policy refuses, and says why", func() {
		SetStdioPolicy(func() error { return refuse })
		name := "policy-named"
		DeferCleanup(func() { CloseMCPSessions(name) })
		sessions, err := NamedSessionsFromMCPConfig(name, none, helperServer("healthy"), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessions).To(HaveLen(1))
		Expect(sessions[0].Session).To(BeNil())
		Expect(sessions[0].Type).To(Equal("stdio"))
		Expect(sessions[0].Error).To(ContainSubstring("mcp_stdio is off"))
	})

	It("does not start a stdio server on the legacy path", func() {
		SetStdioPolicy(func() error { return refuse })
		name := "policy-legacy"
		DeferCleanup(func() { CloseMCPSessions(name) })
		sessions, err := SessionsFromMCPConfig(name, none, helperServer("healthy"))
		Expect(err).NotTo(HaveOccurred())
		Expect(sessions).To(BeEmpty())
	})

	It("closes a live stdio session when the policy turns it off", func() {
		name := "policy-live"
		DeferCleanup(func() { CloseMCPSessions(name) })
		sessions, err := NamedSessionsFromMCPConfig(name, none, helperServer("healthy"), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessions[0].Session).NotTo(BeNil())

		SetStdioPolicy(func() error { return refuse })
		sessions, err = NamedSessionsFromMCPConfig(name, none, helperServer("healthy"), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(sessions).To(HaveLen(1))
		Expect(sessions[0].Session).To(BeNil())
		Expect(sessions[0].Error).To(ContainSubstring("mcp_stdio is off"))
	})

	It("sends no stdio server to an agent worker when the policy refuses", func() {
		stdio := helperServer("healthy")
		Expect(withoutRefusedStdio(stdio).Servers).To(HaveLen(1))
		SetStdioPolicy(func() error { return refuse })
		Expect(withoutRefusedStdio(stdio).Servers).To(BeEmpty())
	})
})
