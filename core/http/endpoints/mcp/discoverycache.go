package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/buildtrace"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"
	"github.com/mudler/xlog"
)

// discoveryTTL is how long a frontend reuses what an agent worker answered.
// The worker is not asked to say when a server changes its tools, so the time
// is short. A change of the model's MCP configuration is another key.
const discoveryTTL = 30 * time.Second

// DiscoveryCache keeps the answers of remote MCP discovery, per instance, so
// that a chat that is built again and again asks an agent worker once in a
// while and not each time. It holds tool definitions only: who may use them is
// decided by the caller at each build, and a call always goes to the server.
type DiscoveryCache struct {
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu      sync.Mutex
	entries map[[sha256.Size]byte]*discovery
}

type discovery struct {
	done chan struct{}
	at   time.Time
	resp *mcpRemote.MCPDiscoveryResponse
	err  error
}

func (c *DiscoveryCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// discover answers from the cache or asks once for all who ask together. An
// answer that reports a failure is not kept. The request does not end with
// ctx, so a caller that stops waiting leaves the answer for the next one; it
// is bounded by the discovery timeout.
func (c *DiscoveryCache) discover(ctx context.Context, control AgentControl, model string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
) (*mcpRemote.MCPDiscoveryResponse, error) {
	enabledServers = slices.Sorted(slices.Values(enabledServers))
	raw, err := json.Marshal([]any{model, remote, stdio, enabledServers})
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256(raw)
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[[sha256.Size]byte]*discovery{}
	}
	for k, e := range c.entries {
		if e.stale(c.now()) {
			delete(c.entries, k)
		}
	}
	e := c.entries[key]
	if e == nil {
		e = &discovery{done: make(chan struct{})}
		c.entries[key] = e
		names := enabledServers
		if len(names) == 0 {
			names = append(sortedKeys(remote.Servers), sortedKeys(stdio.Servers)...)
		}
		done := buildtrace.Start(ctx, "mcp:"+strings.Join(names, ","))
		go func(ctx context.Context) {
			resp, err := DiscoverMCPToolsRemote(ctx, control, model, remote, stdio, enabledServers)
			done()
			c.mu.Lock()
			defer c.mu.Unlock()
			e.resp, e.err, e.at = resp, err, c.now()
			if !complete(resp, err) && c.entries[key] == e {
				delete(c.entries, key)
			}
			close(e.done)
		}(context.WithoutCancel(ctx))
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.resp, e.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// stale is read with the cache locked. An answer still on its way is not.
func (e *discovery) stale(now time.Time) bool {
	return !e.at.IsZero() && now.Sub(e.at) >= discoveryTTL
}

func complete(resp *mcpRemote.MCPDiscoveryResponse, err error) bool {
	if err != nil || resp == nil || resp.Error != "" {
		return false
	}
	for _, s := range resp.Servers {
		if s.Error != "" {
			return false
		}
	}
	return true
}

// NewToolExecutor is NewToolExecutor that reuses a recent discovery of an
// agent worker.
func (c *DiscoveryCache) NewToolExecutor(ctx context.Context, control AgentControl, model string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
) ToolExecutor {
	if control == nil {
		return NewToolExecutor(ctx, nil, model, remote, stdio, enabledServers)
	}
	e := &DistributedToolExecutor{agentControl: control, modelName: model, remote: remote, stdio: stdio, enabled: enabledServers}
	resp, err := c.discover(ctx, control, model, remote, stdio, enabledServers)
	if err != nil {
		xlog.Error("Failed to discover MCP tools (distributed)", "error", err)
	} else if resp != nil {
		e.toolDefs = enabledToolDefs(resp.Tools, enabledServers)
	}
	return e
}
