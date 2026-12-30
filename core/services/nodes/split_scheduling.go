// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
	"fmt"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// FindNodeWithVRAMForEngine is FindNodeWithVRAM with the usable memory of the
// node's attached split workers added for engine. It keeps the same ordering
// and reservations; engine "" is the plain local-only query.
func (r *NodeRegistry) FindNodeWithVRAMForEngine(ctx context.Context, minBytes uint64, engine string, nodeIDs []string) (*BackendNode, error) {
	if normalizeSplitEngine(engine) == "" {
		if nodeIDs != nil {
			return r.FindNodeWithVRAMFromSet(ctx, minBytes, nodeIDs)
		}
		return r.FindNodeWithVRAM(ctx, minBytes)
	}
	if nodeIDs != nil && len(nodeIDs) == 0 {
		// Match FindNodeWithVRAMFromSet's answer for an empty candidate set.
		return r.FindNodeWithVRAMFromSet(ctx, minBytes, nodeIDs)
	}
	extra, err := r.SplitMemoryForEngine(ctx, engine, nodeIDs)
	if err != nil {
		xlog.Warn("Could not read the attached split workers; placing with local memory only", "engine", engine, "error", err)
	}
	if len(extra) == 0 {
		if nodeIDs != nil {
			return r.FindNodeWithVRAMFromSet(ctx, minBytes, nodeIDs)
		}
		return r.FindNodeWithVRAM(ctx, minBytes)
	}
	return r.findNodeWithVRAMAndExtra(ctx, minBytes, nodeIDs, extra)
}

func (r *NodeRegistry) findNodeWithVRAMAndExtra(ctx context.Context, minBytes uint64, nodeIDs []string, extra map[string]uint64) (*BackendNode, error) {
	db := r.db.WithContext(ctx)
	q := db.Where("status = ? AND node_type = ?", StatusHealthy, NodeTypeBackend)
	if nodeIDs != nil {
		q = q.Where("id IN ?", nodeIDs)
	}
	var nodes []BackendNode
	if err := q.Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("listing nodes for a memory fit: %w", err)
	}

	var loads []struct {
		NodeID        string
		TotalInFlight int
	}
	if err := currentModelRevision(db.Model(&NodeModel{})).
		Select("node_id, COALESCE(SUM(in_flight), 0) as total_in_flight").
		Where("node_models.state = ?", "loaded").
		Group("node_id").
		Scan(&loads).Error; err != nil {
		return nil, fmt.Errorf("reading loaded replicas for a memory fit: %w", err)
	}
	loaded := make(map[string]int, len(loads))
	for _, l := range loads {
		loaded[l.NodeID] = l.TotalInFlight
	}
	ranks := r.nodeRanks(ctx)

	var bestIdle, bestLoaded *BackendNode
	bestIdleOrder, bestIdleWeight := uint64(0), 0
	bestLoadedOrder, bestLoadedInflight, bestLoadedWeight := uint64(0), 0, 0
	for i := range nodes {
		n := &nodes[i]
		x := extra[n.ID]
		if freeWithSplit(n, x, true) < minBytes {
			continue
		}
		order := freeWithSplit(n, x, false)
		weight := ranks[n.ID].weight
		inflight, isLoaded := loaded[n.ID]
		if !isLoaded {
			if bestIdle == nil || order > bestIdleOrder ||
				(order == bestIdleOrder && weight > bestIdleWeight) ||
				(order == bestIdleOrder && weight == bestIdleWeight && n.ID < bestIdle.ID) {
				bestIdle, bestIdleOrder, bestIdleWeight = n, order, weight
			}
			continue
		}
		if bestLoaded == nil || inflight < bestLoadedInflight ||
			(inflight == bestLoadedInflight && order > bestLoadedOrder) ||
			(inflight == bestLoadedInflight && order == bestLoadedOrder && weight > bestLoadedWeight) ||
			(inflight == bestLoadedInflight && order == bestLoadedOrder && weight == bestLoadedWeight && n.ID < bestLoaded.ID) {
			bestLoaded, bestLoadedOrder, bestLoadedInflight, bestLoadedWeight = n, order, inflight, weight
		}
	}
	if bestIdle != nil {
		return bestIdle, nil
	}
	if bestLoaded != nil {
		return bestLoaded, nil
	}
	if nodeIDs != nil {
		return nil, fmt.Errorf("no healthy nodes in set with %d bytes available VRAM: %w", minBytes, gorm.ErrRecordNotFound)
	}
	return nil, fmt.Errorf("no healthy nodes with %d bytes available VRAM: %w", minBytes, gorm.ErrRecordNotFound)
}

// ReserveVRAMForEngine is ReserveVRAM with the usable split-worker memory of
// engine added to the admission check. The conditional update still deducts
// the reservation atomically, so concurrent placements cannot oversubscribe
// the combined capacity.
func (r *NodeRegistry) ReserveVRAMForEngine(ctx context.Context, nodeID string, bytes uint64, engine string) error {
	if bytes == 0 {
		return nil
	}
	engine = normalizeSplitEngine(engine)
	if engine == "" {
		return r.ReserveVRAM(ctx, nodeID, bytes)
	}
	extra, err := r.SplitMemoryForEngine(ctx, engine, []string{nodeID})
	if err != nil {
		xlog.Warn("Could not read the attached split workers; reserving local memory only", "engine", engine, "node", nodeID, "error", err)
		return r.ReserveVRAM(ctx, nodeID, bytes)
	}
	split := extra[nodeID]
	if split == 0 {
		return r.ReserveVRAM(ctx, nodeID, bytes)
	}
	res := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND (available_vram + ?) >= (reserved_vram + ?)", nodeID, split, bytes).
		UpdateColumn(ColReservedVRAM, gorm.Expr("reserved_vram + ?", bytes))
	if res.Error != nil {
		return fmt.Errorf("reserving %d bytes on node %s: %w", bytes, nodeID, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrInsufficientVRAM
	}
	return nil
}

// freeVRAMWithExtra is the effectively-free memory of a node with extra split
// bytes added, keeping the node's reservation and reclaimer headroom deducted.
func freeVRAMWithExtra(n *BackendNode, extra uint64) uint64 {
	return freeWithSplit(n, extra, true)
}

// freeWithSplit computes the free (withHeadroom) or ordering (without the
// reclaimer headroom) figure of a node with extra split bytes. It saturates
// instead of wrapping when reservations exceed the capacity.
func freeWithSplit(n *BackendNode, extra uint64, withHeadroom bool) uint64 {
	avail := saturatingAdd(n.AvailableVRAM, extra)
	deduct := n.ReservedVRAM
	if withHeadroom {
		deduct = saturatingAdd(deduct, n.HeadroomVRAM)
	}
	if avail <= deduct {
		return 0
	}
	return avail - deduct
}

// splitMemoryForNode returns the usable split memory of one node for engine.
func (r *SmartRouter) splitMemoryForNode(ctx context.Context, nodeID, engine string) uint64 {
	m, err := r.splitMemoryForEngine(ctx, engine, []string{nodeID})
	if err != nil {
		xlog.Warn("Could not read the attached split workers; continuing with local memory", "node", nodeID, "engine", engine, "error", err)
		return 0
	}
	return m[nodeID]
}

func (r *SmartRouter) splitMemoryForEngine(ctx context.Context, engine string, nodeIDs []string) (map[string]uint64, error) {
	if normalizeSplitEngine(engine) == "" || r.registry == nil {
		return nil, nil
	}
	src, ok := r.registry.(interface {
		SplitMemoryForEngine(context.Context, string, []string) (map[string]uint64, error)
	})
	if !ok {
		return nil, nil
	}
	return src.SplitMemoryForEngine(ctx, engine, nodeIDs)
}

func (r *SmartRouter) findNodeWithVRAM(ctx context.Context, need uint64, engine string, candidateNodeIDs []string) (*BackendNode, error) {
	if finder, ok := r.registry.(interface {
		FindNodeWithVRAMForEngine(context.Context, uint64, string, []string) (*BackendNode, error)
	}); ok && normalizeSplitEngine(engine) != "" {
		return finder.FindNodeWithVRAMForEngine(ctx, need, engine, candidateNodeIDs)
	}
	if candidateNodeIDs != nil {
		return r.registry.FindNodeWithVRAMFromSet(ctx, need, candidateNodeIDs)
	}
	return r.registry.FindNodeWithVRAM(ctx, need)
}

func (r *SmartRouter) reserveVRAM(ctx context.Context, nodeID string, bytes uint64, engine string) error {
	if reserver, ok := r.registry.(interface {
		ReserveVRAMForEngine(context.Context, string, uint64, string) error
	}); ok && normalizeSplitEngine(engine) != "" {
		return reserver.ReserveVRAMForEngine(ctx, nodeID, bytes, engine)
	}
	return r.registry.ReserveVRAM(ctx, nodeID, bytes)
}
