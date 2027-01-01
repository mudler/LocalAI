package nodes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrInsufficientMemory means no candidate node has enough free GPU memory for
// the model, and evicting idle models cannot free enough either. It also wraps
// ErrNoAvailableNodes, so the HTTP layer answers 503 and the caller retries:
// a model finishing its requests, a node joining or failover can change the
// answer within seconds.
var ErrInsufficientMemory = errors.New("no node has enough free memory")

// memoryFitPlan is one way to make room for a model: the node, and the idle
// replicas on it to evict first. An empty evict list means the node fits now.
type memoryFitPlan struct {
	node  BackendNode
	evict []NodeModel
	// split is the usable attached split-worker memory counted for the node
	// in this plan.
	split uint64
}

// nodeMemoryCeiling is the most GPU memory a node can ever give one model: its
// total, or the operator's budget when that is lower.
func nodeMemoryCeiling(n *BackendNode) uint64 {
	if n.VRAMBudgetBytes > 0 && n.VRAMBudgetBytes < n.TotalVRAM {
		return n.VRAMBudgetBytes
	}
	return n.TotalVRAM
}

// planMemoryFit finds the candidate node where evicting idle models frees
// enough GPU memory for a model that needs `need` bytes. It returns nil when no
// node can make room. A nil candidateNodeIDs means every healthy node.
//
// The registry does not record how much memory each replica uses, only what
// the worker reports for the whole node. The plan therefore charges each
// loaded replica an equal share of the node's used memory. The worker's next
// heartbeat reports the real free memory, and a load that still does not fit
// fails on the worker and is retried. Nodes that report no GPU memory are not
// planned here (see memoryUnknownNodes).
//
// The plan prefers the node that needs the fewest evictions, then the one with
// the most free memory already. evictFirst, when set, is a replica already
// planned for eviction (a concurrency-group conflict): on its node it is
// counted first, so the plan does not pick another replica in its place.
func (r *SmartRouter) planMemoryFit(ctx context.Context, need uint64, candidateNodeIDs []string, evictFirst *NodeModel, engine string) (*memoryFitPlan, error) {
	return r.planMemoryFitOf(ctx, need, candidateNodeIDs, evictFirst, false, engine)
}

// planAdvisoryMemoryFit is planMemoryFit for an advisory size estimate, one
// read from a local weight file. It plans only on nodes whose policy allows
// distributed_memory_eviction (the node's own value, else the cluster
// setting), and only with replicas that serve no request, even with
// force_eviction_when_busy: the estimate can be too high, and a guess must
// not interrupt a request. The order and the protections are those of every
// other eviction (evictionOrder, evictableReplicas, model_swap).
func (r *SmartRouter) planAdvisoryMemoryFit(ctx context.Context, need uint64, candidateNodeIDs []string, evictFirst *NodeModel, engine string) (*memoryFitPlan, error) {
	return r.planMemoryFitOf(ctx, need, candidateNodeIDs, evictFirst, true, engine)
}

func (r *SmartRouter) planMemoryFitOf(ctx context.Context, need uint64, candidateNodeIDs []string, evictFirst *NodeModel, advisory bool, engine string) (*memoryFitPlan, error) {
	if r.db == nil {
		return nil, nil // no row locks, so no safe eviction
	}
	db := r.db.WithContext(ctx)
	q := db.Where("status = ? AND node_type = ? AND total_vram > 0", StatusHealthy, NodeTypeBackend)
	if candidateNodeIDs != nil {
		if len(candidateNodeIDs) == 0 {
			return nil, nil
		}
		q = q.Where("id IN ?", candidateNodeIDs)
	}
	var nodes []BackendNode
	if err := q.Order("name ASC").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("listing nodes for a memory fit: %w", err)
	}
	splitMemory, err := r.splitMemoryForEngine(ctx, engine, candidateNodeIDs)
	if err != nil {
		xlog.Warn("Could not read the attached split workers; planning with local memory only", "engine", engine, "error", err)
		splitMemory = nil
	}

	var best *memoryFitPlan
	for i := range nodes {
		n := &nodes[i]
		if advisory && !r.nodePolicy(n).DistributedMemoryEviction {
			continue
		}
		split := splitMemory[n.ID]
		localCeiling := nodeMemoryCeiling(n)
		ceiling := saturatingAdd(localCeiling, split)
		if ceiling < need {
			continue // even empty, this node cannot hold the model
		}
		free := freeVRAMWithExtra(n, split)
		if free >= need {
			plan := &memoryFitPlan{node: *n, split: split}
			if best == nil || len(best.evict) > 0 || freeVRAMWithExtra(&best.node, best.split) < free {
				best = plan
			}
			continue
		}
		var loaded int64
		if err := currentModelRevision(db.Model(&NodeModel{})).
			Where("node_models.node_id = ? AND node_models.state = ?", n.ID, "loaded").
			Count(&loaded).Error; err != nil {
			return nil, fmt.Errorf("counting replicas on node %s: %w", n.Name, err)
		}
		if loaded == 0 {
			continue // the memory is used by something the scheduler cannot evict
		}
		used := uint64(0)
		if localCeiling > n.AvailableVRAM {
			used = localCeiling - n.AvailableVRAM
		}
		share := used / uint64(loaded)
		if share == 0 {
			continue
		}
		var evictable []NodeModel
		if !r.nodePolicy(n).ModelSwap {
			continue // nothing may be unloaded on this node for a load
		}
		force := r.forceEviction() && !advisory
		if err := r.evictableReplicasOf(db.Model(&NodeModel{}), []string{n.ID}, force).
			Order(r.evictionOrder()).
			Find(&evictable).Error; err != nil {
			return nil, fmt.Errorf("listing evictable replicas on node %s: %w", n.Name, err)
		}
		if evictFirst != nil && evictFirst.NodeID == n.ID {
			if i := slices.IndexFunc(evictable, func(nm NodeModel) bool { return nm.ID == evictFirst.ID }); i > 0 {
				first := evictable[i]
				copy(evictable[1:i+1], evictable[:i])
				evictable[0] = first
			}
		}
		freed := free
		var evict []NodeModel
		for _, nm := range evictable {
			if freed >= need {
				break
			}
			evict = append(evict, nm)
			freed += share
		}
		if freed < need {
			continue
		}
		if best == nil || len(evict) < len(best.evict) ||
			(len(evict) == len(best.evict) && free > freeVRAMWithExtra(&best.node, best.split)) {
			best = &memoryFitPlan{node: *n, evict: evict, split: split}
		}
	}
	return best, nil
}

// makeRoom runs the eviction that p planned on its node, if it is still
// needed, and settles the replica slot. The caller runs it only once it owns
// the load of the model on that node, so a lost claim evicts nothing and two
// frontends never evict for the same load.
//
// It fails with a retryable error when a replica in the plan stopped being
// evictable (it took a request, for example): the node then has no room, and
// placing the model there anyway would fail on the worker or push out a model
// that is serving.
func (r *SmartRouter) makeRoom(ctx context.Context, modelID string, p *replicaPlacement) error {
	room := p.room
	p.room = roomPlan{}
	if err := r.runRoomPlan(ctx, modelID, p, room); err != nil {
		return err
	}
	// The model limit last, on a fresh count: an eviction of the plan may
	// have been skipped (the node had the memory by then, or a slot came
	// free), so the plan's evictions are not counted in advance.
	return r.makeRoomForLimit(ctx, modelID, p)
}

// runRoomPlan runs the group, memory and LRU evictions of room on the node of p.
func (r *SmartRouter) runRoomPlan(ctx context.Context, modelID string, p *replicaPlacement, room roomPlan) error {
	groupEvicted := ""
	if room.group != nil {
		if r.evictReplica(ctx, *room.group) {
			groupEvicted = room.group.ID
			xlog.Info("Evicted a model that shares a concurrency group with the one being loaded",
				"model", modelID, "node", p.node.Name, "evicted", room.group.ModelName)
			// The memory plan counts the same replica; it is gone now.
			room.memory = slices.DeleteFunc(room.memory, func(nm NodeModel) bool { return nm.ID == groupEvicted })
		} else {
			// It took a request or is gone. Without a memory plan the load
			// goes ahead beside it, as before.
			xlog.Info("A conflicting replica chosen for eviction is no longer idle",
				"model", modelID, "node", p.node.Name, "replica_of", room.group.ModelName)
		}
	}
	if len(room.memory) > 0 && r.stillShortOfMemory(ctx, p) {
		evicted := make([]NodeModel, 0, len(room.memory))
		for _, nm := range room.memory {
			if room.advisory {
				// The estimate is advisory: a replica that took a request
				// stays, and the load goes ahead with the room there is.
				if r.evictReplicaOf(ctx, nm, false) {
					evicted = append(evicted, nm)
				} else {
					xlog.Info("A replica chosen for eviction is no longer idle; keeping it and loading the model anyway, as its size estimate is advisory",
						"model", modelID, "node", p.node.Name, "replica_of", nm.ModelName)
				}
				continue
			}
			if !r.evictReplica(ctx, nm) {
				xlog.Info("A replica chosen for eviction is no longer idle; not placing the model on a node without room",
					"model", modelID, "node", p.node.Name, "replica_of", nm.ModelName)
				return insufficientMemoryError(modelID, p.estimatedVRAM)
			}
			evicted = append(evicted, nm)
		}
		if len(evicted) > 0 {
			reason := "size estimate"
			if room.advisory {
				reason = "size estimate from the weight file (distributed_memory_eviction)"
			}
			xlog.Info("Evicted idle models to make room for a model", "model", modelID, "node", p.node.Name,
				"required_vram", vram.FormatBytes(p.estimatedVRAM), "free_vram", vram.FormatBytes(freeVRAMWithExtra(p.node, p.splitBytes)),
				"evicted", replicaModelNames(evicted), "reason", reason)
			r.announceMemoryEviction(MemoryEvictionEvent{Node: p.node.Name, NodeID: p.node.ID, Model: modelID,
				Evicted: replicaModelNames(evicted), Advisory: room.advisory})
		}
	}
	if room.lru == nil {
		return nil
	}
	maxSlots := max(p.node.MaxReplicasPerModel, 1)
	if room.slotPending {
		// A slot may have come free since the plan.
		idx, err := r.registry.NextFreeReplicaIndex(ctx, p.node.ID, modelID, maxSlots)
		if err == nil {
			p.replicaIdx = idx
			return nil
		}
		if !errors.Is(err, ErrNoFreeSlot) {
			return fmt.Errorf("determining free replica slot on %s: %w", p.node.Name, err)
		}
	}
	switch {
	case room.lru.ID == groupEvicted:
		// Evicted above as the group conflict.
	case !r.evictReplica(ctx, *room.lru):
		// The planned replica took a request or is gone. Another idle one on
		// the same node will do; the load is claimed for this node.
		if _, err := r.evictLRUAndFreeNodeFrom(ctx, []string{p.node.ID}); err != nil {
			return fmt.Errorf("no room on %s for %s and eviction failed: %w", p.node.Name, modelID, errors.Join(err, ErrNoAvailableNodes))
		}
	default:
		xlog.Info("Evicted LRU model to free capacity",
			"node", room.lru.NodeID, "model", room.lru.ModelName, "lastUsed", room.lru.LastUsed, "for", modelID)
	}
	if room.slotPending {
		idx, err := r.registry.NextFreeReplicaIndex(ctx, p.node.ID, modelID, maxSlots)
		if err != nil {
			return fmt.Errorf("no replica slot on %s after eviction: %w", p.node.Name, err)
		}
		p.replicaIdx = idx
	}
	return nil
}

// stillShortOfMemory reads the node again and reports whether it still lacks
// the memory p needs. A read that fails keeps the plan.
func (r *SmartRouter) stillShortOfMemory(ctx context.Context, p *replicaPlacement) bool {
	node, err := r.registry.Get(ctx, p.node.ID)
	if err != nil || node == nil {
		return true
	}
	split := uint64(0)
	if p.splitEngine != "" {
		split = r.splitMemoryForNode(ctx, node.ID, p.splitEngine)
	}
	return freeVRAMWithExtra(node, split) < p.estimatedVRAM
}

// evictReplica removes one replica if it is still evictable, and unloads it
// from its worker. The row is locked and checked again with the same rules as
// the LRU eviction, so a replica that took a request since the plan was made
// stays.
func (r *SmartRouter) evictReplica(ctx context.Context, nm NodeModel) bool {
	return r.evictReplicaOf(ctx, nm, r.forceEviction())
}

// evictReplicaOf is evictReplica with the force_eviction_when_busy choice
// given (see evictableReplicasOf).
func (r *SmartRouter) evictReplicaOf(ctx context.Context, nm NodeModel, force bool) bool {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row NodeModel
		if err := r.evictableReplicasOf(tx.Clauses(clause.Locking{Strength: "UPDATE"}), []string{nm.NodeID}, force).
			Where("node_models.id = ?", nm.ID).
			First(&row).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", row.ID).Delete(&NodeModel{}).Error
	})
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			xlog.Warn("Failed to evict replica to make room", "node", nm.NodeID, "model", nm.ModelName, "error", err)
		}
		return false
	}
	if r.unloader != nil {
		nm.UnloadReason = model.StopEvicted
		if uerr := r.unloader.UnloadReplica(nm.NodeID, nm); uerr != nil {
			xlog.Warn("eviction unload failed (model already removed from registry)", "error", uerr)
		}
	}
	return true
}

// memoryUnknownNodes returns the candidates that report no GPU memory at all,
// such as CPU-only workers. Their fit cannot be judged from GPU memory, so a
// model with a size estimate may still be placed there the way it was before
// the memory fit existed. A nil candidateNodeIDs means every healthy node.
func (r *SmartRouter) memoryUnknownNodes(ctx context.Context, candidateNodeIDs []string) ([]string, error) {
	nodes, err := r.registry.FindNodesBySelector(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range nodes {
		if n.TotalVRAM != 0 {
			continue
		}
		if candidateNodeIDs != nil && !slices.Contains(candidateNodeIDs, n.ID) {
			continue
		}
		out = append(out, n.ID)
	}
	return out, nil
}

// MemoryEvictionEvent is one eviction for GPU memory: the models unloaded on
// a node to load another.
type MemoryEvictionEvent struct {
	Node     string
	NodeID   string
	Model    string
	Evicted  []string
	Advisory bool
}

// SetMemoryEvictionHook sets a function that hears each eviction for GPU
// memory, after it ran. It is called on its own goroutine, so it may write to
// a store; the load does not wait for it. nil removes it.
func (r *SmartRouter) SetMemoryEvictionHook(f func(MemoryEvictionEvent)) {
	if f == nil {
		r.onMemoryEviction.Store(nil)
		return
	}
	r.onMemoryEviction.Store(&f)
}

func (r *SmartRouter) announceMemoryEviction(ev MemoryEvictionEvent) {
	if f := r.onMemoryEviction.Load(); f != nil {
		go (*f)(ev)
	}
}

// outOfMemoryMarkers are the words a backend uses when a load runs out of
// memory: llama.cpp, ggml (CUDA, HIP, Vulkan, Metal), PyTorch and the CUDA
// driver.
var outOfMemoryMarkers = []string{
	"out of memory", "out_of_memory", "outofmemory",
	"cudamalloc failed", "hipmalloc failed", "failed to allocate",
	"insufficient memory", "not enough memory",
}

// looksOutOfMemory reports whether a load error reads as running out of memory.
func looksOutOfMemory(msg string) bool {
	msg = strings.ToLower(msg)
	for _, m := range outOfMemoryMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// outOfMemoryHint is the text added to a load error that reads as out of
// memory on a node where eviction for memory is off: the cause and the two
// ways to turn it on. It is empty for any other error, and when eviction is
// on (the hint would then point at a setting that is already set).
func (r *SmartRouter) outOfMemoryHint(node *BackendNode, msg string) string {
	if node == nil || !looksOutOfMemory(msg) || r.nodePolicy(node).DistributedMemoryEviction {
		return ""
	}
	return fmt.Sprintf(" (node %s ran out of memory, and unloading idle models to make room is off for it: "+
		"turn on distributed_memory_eviction in Settings, Models in memory, or allow it for this node with "+
		"PUT /api/nodes/%s/limits {\"distributed_memory_eviction\":\"allow\"} or LOCALAI_DISTRIBUTED_MEMORY_EVICTION=allow on the worker)",
		node.Name, node.ID)
}

// replicaModelNames lists the model names of replicas, sorted and without
// repeats, for a log line.
func replicaModelNames(nms []NodeModel) []string {
	names := make([]string, 0, len(nms))
	for _, nm := range nms {
		names = append(names, nm.ModelName)
	}
	return slices.Compact(slices.Sorted(slices.Values(names)))
}

// insufficientMemoryError is the retryable answer when no node can hold a model.
func insufficientMemoryError(modelID string, need uint64) error {
	return fmt.Errorf("%w for model %s (needs about %s): %w", ErrInsufficientMemory, modelID, vram.FormatBytes(need), ErrNoAvailableNodes)
}
