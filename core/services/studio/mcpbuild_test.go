package studio_test

import (
	"context"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// slowConnectors answers after a delay.
type slowConnectors struct {
	*fakeMCPConnectors
	delay time.Duration
}

func (s *slowConnectors) Resolve(ctx context.Context, user string, refs []string, all bool) ([]mcpconns.Tool, []string) {
	time.Sleep(s.delay)
	return s.fakeMCPConnectors.Resolve(ctx, user, refs, all)
}

var _ = Describe("the MCP servers of a build", func() {
	ctx := context.Background()
	names := func(c studio.AddonRunChoices) string {
		var out []string
		for _, t := range c.Tools {
			out = append(out, t.Name)
		}
		return strings.Join(out, " ")
	}
	// build lists the tools of an agent with one server of the model and one
	// connector, each as slow as given.
	build := func(model, connector time.Duration) (studio.AddonRunChoices, time.Duration) {
		GinkgoHelper()
		slow := &slowConnectors{fakeMCPConnectors: newFakeMCPConnectors(), delay: connector}
		x := newMCPConnRigWith(func(workspace.Actor, string) []studiotest.ToolStep { return nil }, slow.fakeMCPConnectors, func(d *studio.Deps) {
			d.Connectors = slow
			fns := d.MCP
			d.MCP = func(c context.Context, user, m string, only []string, limited bool) (mcpendpoint.ToolExecutor, []string) {
				time.Sleep(model)
				return fns(c, user, m, only, limited)
			}
		}, lookupFn())
		ag, err := x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reader", Model: "m", MCPServers: []string{"crm", "connector:c1"}})
		Expect(err).NotTo(HaveOccurred())
		start := time.Now()
		c, err := x.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		return c, time.Since(start)
	}

	It("asks the model's servers and the connectors side by side", func() {
		_, base := build(0, 0)
		c, took := build(300*time.Millisecond, 300*time.Millisecond)
		Expect(names(c)).To(ContainSubstring("doc_search"))
		Expect(names(c)).To(ContainSubstring("lookup"))
		GinkgoWriter.Println("TIMING two 300ms sources:", took, "baseline", base)
		Expect(took).To(BeNumerically("<", base+500*time.Millisecond))
	})

	It("leaves out a server that does not answer within the budget, and keeps the rest", func() {
		studio.SetMCPBuildBudget(50 * time.Millisecond)
		DeferCleanup(studio.SetMCPBuildBudget, 15*time.Second)
		c, took := build(time.Second, 0)
		Expect(names(c)).To(ContainSubstring("doc_search"))
		Expect(names(c)).NotTo(ContainSubstring("lookup"))
		Expect(took).To(BeNumerically("<", time.Second))
	})
})
