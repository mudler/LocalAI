// SPDX-License-Identifier: MIT
package nodes

// The disk prompt cache of one worker, as the storage view of a node shows it:
// what the worker reports, and the low mark an administrator set for it.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

const nodePromptCacheTimeout = 30 * time.Second

// PromptCacheCategory names the override of the disk prompt cache where a
// storage category is asked for, as in ClearSettings.
const PromptCacheCategory = "prompt_cache"

// ClusterPromptCache are the cluster settings that the view of a worker shows
// next to what the worker reports.
type ClusterPromptCache struct {
	// LowFreeMiB is the cluster low mark, 0 for automatic.
	LowFreeMiB    int
	ReclaimOn     bool
	ReclaimDryRun bool
}

// NodePromptCache is the disk prompt cache of one worker.
type NodePromptCache struct {
	// Reported is false when the worker gave no usage: it is offline, it did
	// not answer, or its version has no disk prompt cache. Error says which.
	Reported  bool   `json:"reported"`
	Error     string `json:"error,omitempty"`
	Enabled   bool   `json:"enabled"`
	OffReason string `json:"off_reason,omitempty"`
	Bytes     int64  `json:"bytes"`
	Files     int    `json:"files"`
	// Status is the state of the disk at the last sweep of the worker.
	Status pc.Status `json:"status"`
	// LowFreeOverrideMiB is the low mark set for this worker, 0 when none.
	LowFreeOverrideMiB int `json:"low_free_override_mib"`
	// ClusterLowFreeMiB is the cluster low mark, 0 for automatic.
	ClusterLowFreeMiB int  `json:"cluster_low_free_mib"`
	ReclaimOn         bool `json:"reclaim_on"`
	ReclaimDryRun     bool `json:"reclaim_dry_run"`
}

// promptCache asks the worker for its disk prompt cache. It returns nil for a
// node that runs no models or is not approved, and on a frontend that cannot
// manage the caches.
func (s *WorkerStorage) promptCache(ctx context.Context, node *BackendNode) *NodePromptCache {
	if s.PromptCache == nil || (node.NodeType != "" && node.NodeType != NodeTypeBackend) || node.AwaitsApproval() {
		return nil
	}
	out := &NodePromptCache{LowFreeOverrideMiB: ReclaimOverrideOf(node).PromptCacheLowFreeMiB()}
	if s.ClusterPromptCache != nil {
		c := s.ClusterPromptCache()
		out.ClusterLowFreeMiB, out.ReclaimOn, out.ReclaimDryRun = c.LowFreeMiB, c.ReclaimOn, c.ReclaimDryRun
	}
	if node.Status == StatusOffline {
		out.Error = "the node is offline"
		return out
	}
	reply, err := s.PromptCache.PromptCacheUsage(ctx, node.ID, nodePromptCacheTimeout)
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Enabled, out.OffReason = reply.Enabled, reply.OffReason
	if len(reply.Usage) > 0 {
		var u pc.NodeUsage
		if err := json.Unmarshal(reply.Usage, &u); err != nil {
			out.Error = "unreadable usage: " + err.Error()
			return out
		}
		out.Bytes, out.Files, out.Status = u.Bytes, u.Files, u.Status
	}
	out.Reported = true
	return out
}
