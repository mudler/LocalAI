// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// SplitReportStale is the age past which a node's split report no longer
// counts: its workers read as offline, and its memory stops adding to the
// node's capacity. It matches the age the split views use.
const SplitReportStale = time.Minute

// The engines that model-split workers serve. They are the values of
// p2psplit.Engine and of workerctl.SplitWorkerReport.Engine.
const (
	SplitEngineLlama = "llama"
	SplitEngineMLX   = "mlx"
)

// SplitAttachment is one active split worker currently attached to a node,
// with the policy the administrator chose for it. It is the current
// assignment from the pairing store, not the state in the node's report:
// capacity counts only workers that are both attached now and online in a
// fresh report.
type SplitAttachment struct {
	DeviceID      string
	NodeID        string
	Engine        string
	AllowSlowPath bool
}

// SplitAttachmentSource returns the active split workers attached to nodes.
// It is installed by P2P sharing; a registry without one counts no split
// memory.
type SplitAttachmentSource func(ctx context.Context) ([]SplitAttachment, error)

// NodeSplitCapacity is the usable memory that attached model-split workers
// add to one node for one engine. It is derived on every read from the fresh
// report of the node, the current attachments and their slow-path choice; it
// is never stored.
type NodeSplitCapacity struct {
	Engine string `json:"engine"`
	// Workers is the number of usable attached workers of this engine.
	Workers int `json:"workers"`
	// MemoryBytes is the memory those workers report.
	MemoryBytes uint64 `json:"memory_bytes"`
	// LocalTotalBytes and LocalAvailableBytes are the node's own capacity for
	// comparison: budgeted VRAM on a GPU node, system RAM otherwise.
	LocalTotalBytes     uint64 `json:"local_total_bytes"`
	LocalAvailableBytes uint64 `json:"local_available_bytes"`
	// CombinedTotalBytes and CombinedAvailableBytes add MemoryBytes to the
	// local figures: what a model of this engine may use across the node and
	// its usable workers.
	CombinedTotalBytes     uint64 `json:"combined_total_bytes"`
	CombinedAvailableBytes uint64 `json:"combined_available_bytes"`
}

// SplitEngineForBackend reports which split-worker engine a backend can use,
// or "" when it never uses model-split workers. Only llama.cpp (its whole
// family, excluding ik-llama.cpp) and MLX distributed use the workers.
func SplitEngineForBackend(backend string) string {
	name := strings.ToLower(config.NormalizeBackendName(backend))
	if at := strings.LastIndex(name, "@"); at >= 0 {
		name = name[at+1:]
	}
	if config.IsLlamaCppBackend(name) {
		return SplitEngineLlama
	}
	for _, suffix := range []string{"-development", "-quantization"} {
		name = strings.TrimSuffix(name, suffix)
	}
	if name == "mlx-distributed" || strings.HasSuffix(name, "-mlx-distributed") {
		return SplitEngineMLX
	}
	return ""
}

// SplitEngineForModel is SplitEngineForBackend for a load, with the model's
// own options taken into account: a model that names its own RPC servers or
// hostfile does not use the attached workers, so its memory must not be
// counted for it.
func SplitEngineForModel(backend string, opts *pb.ModelOptions) string {
	engine := SplitEngineForBackend(backend)
	if engine == "" || opts == nil {
		return engine
	}
	for _, raw := range opts.Options {
		opt := strings.TrimLeft(strings.TrimSpace(raw), "-")
		key, value, ok := strings.Cut(opt, ":")
		if !ok {
			key, value, ok = strings.Cut(opt, "=")
		}
		if !ok {
			key, value = opt, ""
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.ToLower(strings.TrimSpace(value))
		switch engine {
		case SplitEngineLlama:
			if key == "grpc_servers" || key == "rpc_servers" {
				return ""
			}
		case SplitEngineMLX:
			switch key {
			case "hostfile":
				return ""
			case "distributed_backend":
				if value != "" && value != "ring" {
					return ""
				}
			}
		}
	}
	for k := range opts.EnvVars {
		key := strings.ToUpper(strings.TrimSpace(k))
		switch engine {
		case SplitEngineLlama:
			if key == "LLAMACPP_GRPC_SERVERS" {
				return ""
			}
		case SplitEngineMLX:
			if key == "MLX_DISTRIBUTED_HOSTFILE" || key == "MLX_DISTRIBUTED_BACKEND" {
				return ""
			}
		}
	}
	return engine
}

// SetSplitAttachmentSource installs the current-attachment source used to
// derive usable split-worker capacity. nil removes it.
func (r *NodeRegistry) SetSplitAttachmentSource(src SplitAttachmentSource) {
	if src == nil {
		r.splitAttachments.Store(nil)
		return
	}
	r.splitAttachments.Store(&src)
}

type splitEngineBytes struct {
	workers int
	bytes   uint64
}

type splitNodeAdditions struct {
	llama splitEngineBytes
	mlx   splitEngineBytes
}

func (a splitNodeAdditions) forEngine(engine string) splitEngineBytes {
	switch engine {
	case SplitEngineLlama:
		return a.llama
	case SplitEngineMLX:
		return a.mlx
	}
	return splitEngineBytes{}
}

// splitAdditions derives the usable split memory of each node from a fresh
// report, the active attachments and their policy. It fails closed: an
// unreadable source or report adds nothing.
func (r *NodeRegistry) splitAdditions(ctx context.Context, nodeList []BackendNode) map[string]splitNodeAdditions {
	srcp := r.splitAttachments.Load()
	if srcp == nil || *srcp == nil || len(nodeList) == 0 {
		return nil
	}
	devices, err := (*srcp)(ctx)
	if err != nil {
		xlog.Warn("Could not read the attached split workers; not counting split memory", "error", err)
		return nil
	}
	attached := map[string]map[string]SplitAttachment{}
	seenDevice := map[string]struct{}{}
	for _, d := range devices {
		if d.DeviceID == "" || d.NodeID == "" {
			continue
		}
		if _, dup := seenDevice[d.DeviceID]; dup {
			continue // one worker counts once, whatever a source repeats
		}
		// Split invites made before the engine was recorded default to llama.cpp,
		// as the pairing service and the split manager do.
		engine := normalizeSplitEngine(d.Engine)
		if engine == "" && strings.TrimSpace(d.Engine) == "" {
			engine = SplitEngineLlama
		}
		if engine == "" {
			continue
		}
		seenDevice[d.DeviceID] = struct{}{}
		d.Engine = engine
		if attached[d.NodeID] == nil {
			attached[d.NodeID] = map[string]SplitAttachment{}
		}
		attached[d.NodeID][d.DeviceID] = d
	}
	if len(attached) == 0 {
		return nil
	}
	reports, err := r.SplitReports(ctx)
	if err != nil {
		xlog.Warn("Could not read the split reports of the nodes; not counting split memory", "error", err)
		return nil
	}
	now := time.Now()
	out := map[string]splitNodeAdditions{}
	for i := range nodeList {
		n := &nodeList[i]
		if n.NodeType == NodeTypeAgent || !n.SplitServer || !splitNodeCapacityStatus(n.Status) {
			continue
		}
		atts := attached[n.ID]
		if len(atts) == 0 {
			continue
		}
		rep, ok := reports[n.ID]
		if !ok || rep.UpdatedAt.IsZero() || now.Sub(rep.UpdatedAt) > SplitReportStale {
			continue
		}
		seen := map[string]struct{}{}
		var add splitNodeAdditions
		for _, w := range rep.Report.Workers {
			if w.DeviceID == "" {
				continue
			}
			if _, dup := seen[w.DeviceID]; dup {
				continue
			}
			seen[w.DeviceID] = struct{}{}
			att, ok := atts[w.DeviceID]
			if !ok || !splitWorkerUsable(w, att) {
				continue
			}
			if reported := string(w.Engine); reported != "" {
				if normalizeSplitEngine(reported) != att.Engine {
					continue
				}
			}
			switch att.Engine {
			case SplitEngineLlama:
				add.llama.workers++
				add.llama.bytes = saturatingAdd(add.llama.bytes, w.MemoryBytes)
			case SplitEngineMLX:
				add.mlx.workers++
				add.mlx.bytes = saturatingAdd(add.mlx.bytes, w.MemoryBytes)
			}
		}
		if add.llama.bytes > 0 || add.mlx.bytes > 0 {
			out[n.ID] = add
		}
	}
	return out
}

func splitNodeCapacityStatus(status string) bool {
	switch status {
	case StatusOffline, StatusUnhealthy, StatusPending, "registering":
		return false
	}
	return true
}

func normalizeSplitEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case SplitEngineLlama, "llama-cpp", "llama.cpp", "llama-cpp-rpc":
		return SplitEngineLlama
	case SplitEngineMLX, "mlx-distributed":
		return SplitEngineMLX
	}
	return ""
}

func splitWorkerUsable(w workerctl.SplitWorkerReport, att SplitAttachment) bool {
	if w.MemoryBytes == 0 || !strings.EqualFold(w.State, "online") {
		return false
	}
	relayed := strings.EqualFold(w.Path.Kind, "relayed")
	if relayed && !att.AllowSlowPath {
		return false
	}
	if w.Path.Limited && !w.OwnRelay {
		// A public relay never carries model layers, regardless of Use anyway.
		return false
	}
	return true
}

// SplitMemoryForEngine returns the usable attached split-worker memory by
// node ID for one engine. nodeIDs nil means every backend node; a non-nil
// empty slice means none. The result is transient: it is derived from fresh
// reports and current attachments on every call.
func (r *NodeRegistry) SplitMemoryForEngine(ctx context.Context, engine string, nodeIDs []string) (map[string]uint64, error) {
	engine = normalizeSplitEngine(engine)
	out := map[string]uint64{}
	if engine == "" || r.splitAttachments.Load() == nil {
		return out, nil
	}
	if nodeIDs != nil && len(nodeIDs) == 0 {
		return out, nil
	}
	q := r.db.WithContext(ctx).Where("node_type = ? AND split_server = ?", NodeTypeBackend, true)
	if nodeIDs != nil {
		q = q.Where("id IN ?", nodeIDs)
	}
	var nodeList []BackendNode
	if err := q.Find(&nodeList).Error; err != nil {
		return nil, err
	}
	for id, add := range r.splitAdditions(ctx, nodeList) {
		if b := add.forEngine(engine); b.bytes > 0 {
			out[id] = b.bytes
		}
	}
	return out, nil
}

func (r *NodeRegistry) splitCapacitiesForNodes(ctx context.Context, nodeList []BackendNode) map[string][]NodeSplitCapacity {
	out := map[string][]NodeSplitCapacity{}
	additions := r.splitAdditions(ctx, nodeList)
	for i := range nodeList {
		n := &nodeList[i]
		id := n.ID
		add, ok := additions[id]
		if !ok {
			continue
		}
		localTotal, localAvailable := nodeLocalCapacity(n)
		for _, engine := range []string{SplitEngineLlama, SplitEngineMLX} {
			b := add.forEngine(engine)
			if b.bytes == 0 {
				continue
			}
			combinedTotal := saturatingAdd(localTotal, b.bytes)
			combinedAvailable := saturatingAdd(localAvailable, b.bytes)
			if combinedAvailable > combinedTotal {
				combinedAvailable = combinedTotal
			}
			out[id] = append(out[id], NodeSplitCapacity{
				Engine:                 engine,
				Workers:                b.workers,
				MemoryBytes:            b.bytes,
				LocalTotalBytes:        localTotal,
				LocalAvailableBytes:    localAvailable,
				CombinedTotalBytes:     combinedTotal,
				CombinedAvailableBytes: combinedAvailable,
			})
		}
	}
	return out
}

// nodeLocalCapacity is the node's own model memory, budgeted VRAM when it has
// a GPU and system RAM otherwise.
func nodeLocalCapacity(n *BackendNode) (total, available uint64) {
	if n.TotalVRAM > 0 {
		total = nodeMemoryCeiling(n)
		available = min(n.AvailableVRAM, total)
		return total, available
	}
	total = n.TotalRAM
	available = min(n.AvailableRAM, total)
	return total, available
}

func saturatingAdd(a, b uint64) uint64 {
	if a > ^uint64(0)-b {
		return ^uint64(0)
	}
	return a + b
}
