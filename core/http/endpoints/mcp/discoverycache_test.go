package mcp_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"
	"github.com/mudler/LocalAI/pkg/functions"
)

type countingControl struct {
	asked  atomic.Int64
	delay  time.Duration
	broken atomic.Bool
}

func (c *countingControl) ExecuteMCPTool(context.Context, mcpRemote.MCPToolRequest) (*mcpRemote.MCPToolResponse, error) {
	return &mcpRemote.MCPToolResponse{}, nil
}

func (c *countingControl) DiscoverMCPTools(context.Context, mcpRemote.MCPDiscoveryRequest) (*mcpRemote.MCPDiscoveryResponse, error) {
	c.asked.Add(1)
	time.Sleep(c.delay)
	resp := &mcpRemote.MCPDiscoveryResponse{Tools: []mcpRemote.MCPToolDef{{ServerName: "crm", ToolName: "find", Function: functions.Function{Name: "find"}}}}
	if c.broken.Load() {
		resp.Servers = []mcpRemote.MCPServerInfo{{Name: "crm", Error: "down"}}
	}
	return resp, nil
}

var _ = Describe("the cache of remote MCP discovery", func() {
	var (
		now     time.Time
		control *countingControl
		cache   *mcpendpoint.DiscoveryCache
	)
	BeforeEach(func() {
		now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		control = &countingControl{}
		cache = &mcpendpoint.DiscoveryCache{Now: func() time.Time { return now }}
	})
	discover := func(ctx context.Context, url string) bool {
		remote := config.MCPGenericConfig[config.MCPRemoteServers]{Servers: config.MCPRemoteServers{"crm": {URL: url}}}
		return cache.NewToolExecutor(ctx, control, "m", remote, config.MCPGenericConfig[config.MCPSTDIOServers]{}, nil).HasTools()
	}

	It("asks a worker once until the answer is old or the configuration changes", func() {
		ctx := context.Background()
		Expect(discover(ctx, "http://a.invalid")).To(BeTrue())
		Expect(discover(ctx, "http://a.invalid")).To(BeTrue())
		Expect(control.asked.Load()).To(Equal(int64(1)))
		discover(ctx, "http://b.invalid")
		Expect(control.asked.Load()).To(Equal(int64(2)), "another configuration")
		now = now.Add(31 * time.Second)
		discover(ctx, "http://a.invalid")
		Expect(control.asked.Load()).To(Equal(int64(3)))
	})

	It("does not keep an answer with a server that failed", func() {
		control.broken.Store(true)
		discover(context.Background(), "http://a.invalid")
		discover(context.Background(), "http://a.invalid")
		Expect(control.asked.Load()).To(Equal(int64(2)))
	})

	It("asks once for callers that ask together, and keeps the answer of a caller that left", func() {
		control.delay = 50 * time.Millisecond
		gone, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		Expect(discover(gone, "http://a.invalid")).To(BeFalse())
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				defer GinkgoRecover()
				Expect(discover(context.Background(), "http://a.invalid")).To(BeTrue())
			})
		}
		wg.Wait()
		Expect(control.asked.Load()).To(Equal(int64(1)))
	})
})
