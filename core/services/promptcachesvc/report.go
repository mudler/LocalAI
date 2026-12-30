package promptcachesvc

import (
	"context"
	"sort"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// ModelUsage is the disk prompt cache of one model on one node.
type ModelUsage struct {
	// Model is the name of the model configuration, empty when no installed
	// model has these files (a deleted model, or a changed model file).
	Model   string `json:"model,omitempty"`
	Model16 string `json:"model16"`
	Bytes   int64  `json:"bytes"`
	Files   int    `json:"files"`
}

// NodeStatus is the disk prompt cache of one node.
type NodeStatus struct {
	// NodeID is the id of the node in the cluster, empty for this server.
	NodeID string `json:"node_id,omitempty"`
	Node   string `json:"node"`
	// Enabled is false when the tier is off on the node; Error says why a
	// node gave no usage (offline, no answer).
	Enabled bool `json:"enabled"`
	// OffReason says why the tier is off on the node: no_path,
	// switched_off, network_disk or not_writable.
	OffReason string `json:"off_reason,omitempty"`
	Error     string `json:"error,omitempty"`
	// CanReclaim is true when an administrator can run the reclaimer of the
	// node from this server ("Free space now").
	CanReclaim bool         `json:"can_reclaim,omitempty"`
	Bytes      int64        `json:"bytes"`
	Files      int          `json:"files"`
	Namespaces int          `json:"namespaces"`
	Status     pc.Status    `json:"status"`
	Models     []ModelUsage `json:"models"`
	// Cluster is what the node does for the cluster copy; absent for a node
	// that did not answer, and outside distributed mode.
	Cluster *NodeClusterStatus `json:"cluster,omitempty"`
}

// NodeClusterStatus is what one node does for the cluster copy. The counters
// start at the start of the worker.
type NodeClusterStatus struct {
	// Supported is false for a worker of a version without the cluster copy.
	Supported bool `json:"supported"`
	// BacklogFiles and BacklogBytes wait for their upload.
	BacklogFiles  int   `json:"backlog_files"`
	BacklogBytes  int64 `json:"backlog_bytes"`
	UploadedBytes int64 `json:"uploaded_bytes"`
	// Pulls counts the entries fetched from the store. A pulled entry that
	// the backend read is a hit, one that it did not read in time a miss.
	Pulls  int64 `json:"pulls"`
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
	// Skipped counts the entries not uploaded, by reason: too_large,
	// superseded, opt_out or purged.
	Skipped        map[string]int64 `json:"skipped,omitempty"`
	LastError      string           `json:"last_error,omitempty"`
	LastErrorAgeMs int64            `json:"last_error_age_ms,omitempty"`
}

// ClusterStatus is the state of the cluster copy of a distributed cluster.
type ClusterStatus struct {
	// Enabled is true when the switch is on and nothing stands in the way.
	Enabled bool `json:"enabled"`
	// OffReason says why the copy does not run although the switch is on:
	// disk_cache_off or no_common_store.
	OffReason string `json:"off_reason,omitempty"`
	// Store is what the central store holds; absent while the switch is off.
	Store *StoreStatus `json:"store,omitempty"`
	// Pulls, Hits and Misses sum the nodes that answered.
	Pulls  int64 `json:"pulls"`
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
}

// StoreStatus is what the central store holds.
type StoreStatus struct {
	// Kind is s3 or frontend.
	Kind     string `json:"kind"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	MaxBytes int64  `json:"max_bytes"`
}

// clusterReporter is a Nodes that has a cluster copy.
type clusterReporter interface {
	ClusterStatus(ctx context.Context) *ClusterStatus
}

func nodeCluster(u *workerctl.PromptCacheClusterUsage) *NodeClusterStatus {
	if u == nil {
		return &NodeClusterStatus{}
	}
	return &NodeClusterStatus{
		Supported: true, BacklogFiles: u.BacklogFiles, BacklogBytes: u.BacklogBytes, UploadedBytes: u.UploadedBytes,
		Pulls: u.Pulled, Hits: u.PullHits, Misses: u.PullMisses, Skipped: u.Skipped,
		LastError: u.LastError, LastErrorAgeMs: u.LastErrorAgeMs,
	}
}

// StatusReport is the disk prompt cache of every node a Nodes reaches.
type StatusReport struct {
	// Enabled is the global switch with a place to keep the files.
	Enabled bool `json:"enabled"`
	// Shared is true when every user shares one namespace.
	Shared bool         `json:"shared"`
	Nodes  []NodeStatus `json:"nodes"`
	// Total sums the nodes that answered.
	Total Total `json:"total"`
	// Reclaim is the switches and the marks of the disk space reclaimer, as
	// the banner and the inbox items show them next to the link to the
	// settings.
	Reclaim ReclaimSwitches `json:"reclaim"`
	// Cluster is the cluster copy; absent outside distributed mode.
	Cluster *ClusterStatus `json:"cluster,omitempty"`
}

// ReclaimSwitches are the settings that decide what happens when the disk
// runs low. A mark of 0 is automatic.
type ReclaimSwitches struct {
	On              bool `json:"on"`
	DryRun          bool `json:"dry_run"`
	LowFreeMiB      int  `json:"low_free_mib"`
	CriticalFreeMiB int  `json:"critical_free_mib"`
}

// SwitchesOf reads the switches from the configuration.
func SwitchesOf(c config.PromptCacheConfig) ReclaimSwitches {
	return ReclaimSwitches{On: !c.ReclaimDisabled, DryRun: c.ReclaimDryRun, LowFreeMiB: c.LowFreeMiB, CriticalFreeMiB: c.CriticalFreeMiB}
}

// Total is the disk tier of every node that answered.
type Total struct {
	Bytes int64 `json:"bytes"`
	Files int   `json:"files"`
	// CapBytes sums the effective caps of the nodes.
	CapBytes int64 `json:"cap_bytes"`
	// Nodes counts the nodes that answered, Unreachable the ones that did
	// not.
	Nodes       int `json:"nodes"`
	Unreachable int `json:"unreachable"`
}

// ModelNames maps the model16 id of each model configuration to its name.
func ModelNames(cl *config.ModelConfigLoader) map[string]string {
	names := map[string]string{}
	if cl == nil {
		return names
	}
	for _, m := range cl.GetAllModelsConfigs() {
		if m.Model != "" {
			names[promptcache.ModelID(m.Model)] = m.Name
		}
	}
	return names
}

// Report builds the status of the nodes, with the model names.
func Report(ctx context.Context, nodes Nodes, enabled, shared bool, names map[string]string) (StatusReport, error) {
	resp := StatusReport{Enabled: enabled, Shared: shared, Nodes: []NodeStatus{}}
	reports, err := nodes.Usage(ctx)
	if err != nil {
		return resp, err
	}
	if c, ok := nodes.(clusterReporter); ok {
		resp.Cluster = c.ClusterStatus(ctx)
	}
	for _, r := range reports {
		ns := NodeStatus{
			Node: r.Node, NodeID: r.NodeID, Enabled: r.Enabled, OffReason: r.OffReason, Error: r.Error, CanReclaim: r.CanReclaim, Bytes: r.Bytes, Files: r.Files, Namespaces: len(r.Namespaces),
			Status: r.Status, Models: []ModelUsage{},
		}
		if r.Error != "" && r.Files == 0 && r.Status.State == "" {
			resp.Total.Unreachable++
		} else {
			resp.Total.Nodes++
			resp.Total.Bytes += r.Bytes
			resp.Total.Files += r.Files
			resp.Total.CapBytes += r.Status.EffectiveCapBytes
		}
		if resp.Cluster != nil && r.Error == "" {
			ns.Cluster = nodeCluster(r.Cluster)
			resp.Cluster.Pulls += ns.Cluster.Pulls
			resp.Cluster.Hits += ns.Cluster.Hits
			resp.Cluster.Misses += ns.Cluster.Misses
		}
		for id, u := range r.Models {
			ns.Models = append(ns.Models, ModelUsage{Model: names[id], Model16: id, Bytes: u.Bytes, Files: u.Files})
		}
		sort.Slice(ns.Models, func(i, j int) bool { return ns.Models[i].Bytes > ns.Models[j].Bytes })
		resp.Nodes = append(resp.Nodes, ns)
	}
	return resp, nil
}
