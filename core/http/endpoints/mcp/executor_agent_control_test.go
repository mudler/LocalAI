package mcp

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/config"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"
	"github.com/mudler/LocalAI/pkg/functions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type recordingAgentControl struct {
	toolReply      mcpRemote.MCPToolResponse
	discoveryReply mcpRemote.MCPDiscoveryResponse
	discoveries    int
	toolDeadline   time.Time
	discDeadline   time.Time
}

func (r *recordingAgentControl) ExecuteMCPTool(ctx context.Context, _ mcpRemote.MCPToolRequest) (*mcpRemote.MCPToolResponse, error) {
	r.toolDeadline, _ = ctx.Deadline()
	reply := r.toolReply
	return &reply, nil
}

func (r *recordingAgentControl) DiscoverMCPTools(ctx context.Context, _ mcpRemote.MCPDiscoveryRequest) (*mcpRemote.MCPDiscoveryResponse, error) {
	r.discoveries++
	r.discDeadline, _ = ctx.Deadline()
	reply := r.discoveryReply
	return &reply, nil
}

// The distributed mode switch is interface nil-ness: a nil AgentControl must
// keep MCP sessions local, exactly as a nil messaging client did before.
var _ = Describe("MCP routing through AgentControl", func() {
	var (
		remote config.MCPGenericConfig[config.MCPRemoteServers]
		stdio  config.MCPGenericConfig[config.MCPSTDIOServers]
	)

	It("keeps sessions local when no agent control is wired", func() {
		exec := NewToolExecutor(context.Background(), nil, "agent-control-nil", remote, stdio, nil)
		Expect(exec).To(BeAssignableToTypeOf(&LocalToolExecutor{}))
	})

	It("routes to agent workers when agent control is wired", func() {
		ac := &recordingAgentControl{discoveryReply: mcpRemote.MCPDiscoveryResponse{
			Tools: []mcpRemote.MCPToolDef{{ToolName: "weather", Function: functions.Function{Name: "weather"}}},
		}}
		exec := NewToolExecutor(context.Background(), ac, "agent-control-set", remote, stdio, nil)
		Expect(exec).To(BeAssignableToTypeOf(&DistributedToolExecutor{}))
		Expect(ac.discoveries).To(Equal(1))
		Expect(exec.IsTool("weather")).To(BeTrue())
	})

	It("offers only the tools of the enabled servers", func() {
		reply := mcpRemote.MCPDiscoveryResponse{Tools: []mcpRemote.MCPToolDef{
			{ServerName: "crm", ToolName: "find", Function: functions.Function{Name: "find"}},
			{ServerName: "mail", ToolName: "send", Function: functions.Function{Name: "send"}},
		}}
		only := func(exec ToolExecutor) []string {
			fns, err := exec.DiscoverTools(context.Background())
			Expect(err).ToNot(HaveOccurred())
			var names []string
			for _, fn := range fns {
				names = append(names, fn.Name)
			}
			return names
		}

		exec := NewToolExecutor(context.Background(), &recordingAgentControl{discoveryReply: reply}, "agent-control-enabled", remote, stdio, []string{"crm"})
		Expect(only(exec)).To(Equal([]string{"find"}))
		Expect(exec.IsTool("send")).To(BeFalse())

		cache := &DiscoveryCache{}
		ac := &recordingAgentControl{discoveryReply: reply}
		exec = cache.NewToolExecutor(context.Background(), ac, "agent-control-enabled", remote, stdio, []string{"crm"})
		Expect(only(exec)).To(Equal([]string{"find"}))
		Expect(exec.IsTool("send")).To(BeFalse())
		exec = cache.NewToolExecutor(context.Background(), ac, "agent-control-enabled", remote, stdio, nil)
		Expect(only(exec)).To(Equal([]string{"find", "send"}), "another choice of servers has its own answer")
		Expect(ac.discoveries).To(Equal(2))
	})

	It("keeps the worker's tool error text and bounds the call by the tool budget", func() {
		ac := &recordingAgentControl{toolReply: mcpRemote.MCPToolResponse{Error: "tool 'x' not found"}}
		start := time.Now()
		_, err := ExecuteMCPToolCallRemote(context.Background(), ac, "m", remote, stdio, nil, "x", "{}")
		Expect(err).To(MatchError("remote MCP tool error: tool 'x' not found"))
		Expect(ac.toolDeadline).ToNot(BeZero())
		Expect(ac.toolDeadline.Sub(start)).To(BeNumerically("~", config.DefaultMCPToolTimeout, time.Second))
	})

	It("keeps the worker's discovery error text and bounds the call by the discovery budget", func() {
		ac := &recordingAgentControl{discoveryReply: mcpRemote.MCPDiscoveryResponse{Error: "no MCP servers"}}
		start := time.Now()
		_, err := DiscoverMCPToolsRemote(context.Background(), ac, "m", remote, stdio, nil)
		Expect(err).To(MatchError("remote MCP discovery error: no MCP servers"))
		Expect(ac.discDeadline).ToNot(BeZero())
		Expect(ac.discDeadline.Sub(start)).To(BeNumerically("~", config.DefaultMCPDiscoveryTimeout, time.Second))
	})
})
