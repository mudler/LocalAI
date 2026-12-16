package nodes

import (
	"context"
	"errors"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// SetReplicaFitReport records what the backend's memory fit decided for a
// replica's load. Nil clears a report left by an earlier load of the slot.
func (r *NodeRegistry) SetReplicaFitReport(ctx context.Context, nodeID, modelName string, replicaIndex int, report []byte) error {
	return r.setReplicaReport(ctx, nodeID, modelName, replicaIndex, "memory_fit", report)
}

// SetReplicaEngineDefaults records the engine defaults report of a replica's
// load (the devices and what each patch switch does on them). Nil clears it.
func (r *NodeRegistry) SetReplicaEngineDefaults(ctx context.Context, nodeID, modelName string, replicaIndex int, report []byte) error {
	return r.setReplicaReport(ctx, nodeID, modelName, replicaIndex, "engine_defaults", report)
}

func (r *NodeRegistry) setReplicaReport(ctx context.Context, nodeID, modelName string, replicaIndex int, column string, report []byte) error {
	if len(report) == 0 {
		report = nil
	}
	return r.db.WithContext(ctx).Model(&NodeModel{}).
		Where("node_id = ? AND model_name = ? AND replica_index = ?", nodeID, modelName, replicaIndex).
		Update(column, report).Error
}

// recordReplicaFitReport stores the memory fit report of a replica that just
// loaded, so every frontend can show it (the registry row is the shared copy).
// A failure only loses the report.
func (r *SmartRouter) recordReplicaFitReport(ctx context.Context, nodeID, modelID string, replicaIndex int, report []byte) {
	setter, ok := r.registry.(interface {
		SetReplicaFitReport(context.Context, string, string, int, []byte) error
	})
	if !ok {
		return
	}
	if err := setter.SetReplicaFitReport(ctx, nodeID, modelID, replicaIndex, report); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		xlog.Debug("Could not record the memory fit of a replica", "model", modelID, "node", nodeID, "error", err)
	}
}

// recordReplicaEngineDefaults stores the engine defaults report of a replica
// that just loaded, next to its memory fit report. A failure only loses the
// report.
func (r *SmartRouter) recordReplicaEngineDefaults(ctx context.Context, nodeID, modelID string, replicaIndex int, report []byte) {
	setter, ok := r.registry.(interface {
		SetReplicaEngineDefaults(context.Context, string, string, int, []byte) error
	})
	if !ok {
		return
	}
	if err := setter.SetReplicaEngineDefaults(ctx, nodeID, modelID, replicaIndex, report); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		xlog.Debug("Could not record the engine defaults of a replica", "model", modelID, "node", nodeID, "error", err)
	}
}
