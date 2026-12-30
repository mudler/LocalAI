package worker

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/agent"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/gate"
	"github.com/mudler/xlog"
)

// defaultShutdownCacheFlushWait bounds the uploads of a worker that stopped its
// backends. LOCALAI_SHUTDOWN_CACHE_FLUSH_WAIT sets it.
const defaultShutdownCacheFlushWait = 30 * time.Second

// promptCacheCopier is the agent of the cluster copy of this worker. It does
// nothing until the frontends send settings with the cluster copy on.
type promptCacheCopier struct {
	*agent.Agent
	nodeID atomic.Pointer[string]
}

// newPromptCacheCopier builds the agent and attaches it to the worker half.
// It uploads nothing before start gives it the id of the node.
func newPromptCacheCopier(node *promptcachesvc.Node, w *promptcachesvc.Worker, remote agent.Remote, link agent.LinkInfo) *promptCacheCopier {
	c := &promptCacheCopier{}
	c.Agent = agent.New(node.Root(), remote, w.Wire, w.Purged, link,
		agent.WithNode(func() (string, string) {
			if id := c.nodeID.Load(); id != nil {
				return *id, workerIncarnation
			}
			return "", workerIncarnation
		}),
		agent.WithState(node.State),
		agent.WithGate(agent.Gate{
			Decide:  func(in agent.GateInput) agent.GatePlan { return agent.GatePlan(gate.Decide(gate.Input(in))) },
			Overrun: gate.Overrun,
			Link:    &gate.LinkSpeed{},
		}),
	)
	w.AttachCopier(c)
	return c
}

// start runs the uploads of the registered node until ctx ends.
func (c *promptCacheCopier) start(ctx context.Context, nodeID string) {
	c.nodeID.Store(&nodeID)
	go c.Run(ctx)
}

// linkInfo describes the path to the frontend for the cluster copy. A worker
// that did not join over P2P has a direct link of its operator.
func (cfg *Config) linkInfo() (relayed, dataLimited bool) {
	if cfg.join == nil {
		return false, false
	}
	p := cfg.join.host.Path(cfg.join.server)
	return p.Kind == p2pnet.PathRelayed, p.Limited
}

// cacheFlusher uploads the cache entries that are left (agent.Agent).
type cacheFlusher interface {
	Flush(ctx context.Context) (left int, err error)
}

// stopAndFlush ends the serving part of a worker. The backends stop first: they
// write their last cache entries when they end. The uploads come next, for at
// most wait, and the file server last. The worker deregistered before, which
// marks its node offline; its own credential still works for the uploads.
func stopAndFlush(stopBackends func(), cache cacheFlusher, wait time.Duration, stopFiles func()) {
	stopBackends()
	defer stopFiles()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	type result struct {
		left int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		left, err := cache.Flush(ctx)
		done <- result{left, err}
	}()
	// Not only through ctx: a store that hangs must not hold the exit.
	select {
	case r := <-done:
		if r.left > 0 {
			xlog.Warn("Shutting down: prompt cache entries were not copied to the central store", "entries", r.left, "error", r.err)
		}
	case <-ctx.Done():
		xlog.Warn("Shutting down: the upload of the prompt cache entries did not end in time", "wait", wait)
	}
}
