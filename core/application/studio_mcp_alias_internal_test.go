package application

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

// The chat route runs no server tool for a studio chat, so an alias gives its
// chats MCP servers only if studio resolves it as the route does.
var _ = Describe("the MCP servers of a chat on a model alias", func() {
	var a *Application

	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		for name, body := range map[string]string{
			"target": "name: target\nmcp:\n  auto: true\n  remote: '{\"mcpServers\": {\"crm\": {\"url\": \"http://crm.invalid/mcp\"}}}'\n",
			"plain":  "name: plain\nalias: target\n",
			"base":   "name: base\n",
			"helper": "name: helper\nalias: base\nprofile:\n  mcp:\n    auto: true\n    remote: '{\"mcpServers\": {\"wiki\": {\"url\": \"http://wiki.invalid/mcp\"}}}'\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600)).To(Succeed())
		}
		loader := config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())
		a = &Application{applicationConfig: config.NewApplicationConfig(), backendLoader: loader}
	})

	names := func(model string) []string {
		var out []string
		for _, s := range a.studioModelMCPServers(context.Background(), "", model) {
			Expect(s.Auto).To(BeTrue())
			out = append(out, s.Name)
		}
		return out
	}

	It("lists the servers of the target", func() {
		Expect(names("plain")).To(Equal([]string{"crm"}))
	})

	It("lists the servers of the alias's profile", func() {
		Expect(names("helper")).To(Equal([]string{"wiki"}))
		cfg, ok := a.studioMCPModelConfig("helper")
		Expect(ok).To(BeTrue())
		Expect(cfg.MCPSessionKey()).To(Equal("helper"))
	})

	// The allowed tools of an add-on's agent run are kept with a digest of
	// the MCP configuration that serves them: for an alias, the one it
	// resolves to, so a change of the target or of the profile is seen.
	It("gives an alias the digest of the configuration it resolves to", func() {
		digest := func(model string) string {
			list := a.studioModelMCPServers(context.Background(), "", model)
			Expect(list).NotTo(BeEmpty())
			return list[0].Digest
		}
		Expect(digest("plain")).To(Equal(digest("target")))
		Expect(digest("plain")).NotTo(BeEmpty())
		Expect(digest("helper")).NotTo(Equal(digest("plain")))

		dir := GinkgoT().TempDir()
		for name, body := range map[string]string{
			"target": "name: target\nmcp:\n  auto: true\n  remote: '{\"mcpServers\": {\"crm\": {\"url\": \"http://other.invalid/mcp\"}}}'\n",
			"plain":  "name: plain\nalias: target\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600)).To(Succeed())
		}
		before := digest("plain")
		loader := config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())
		a = &Application{applicationConfig: config.NewApplicationConfig(), backendLoader: loader}
		Expect(digest("plain")).NotTo(Equal(before), "the target's servers changed")
	})
})
