// SPDX-License-Identifier: MIT
package nodes

// The storage reclaim state of the workers that every frontend shares. It is
// all in the database: which files were staged to a node, whether a node is
// new enough to be safe around a shared directory, and the overrides of an
// admin. No frontend keeps a copy, so any of them answers alike.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// NodeStagedModel is the files of one model that were staged to one node.
type NodeStagedModel struct {
	NodeID    string `gorm:"primaryKey;size:36"`
	ModelName string `gorm:"primaryKey;size:255"`
	// Files are the paths below the staging directory of the model, one per
	// line.
	Files     string `gorm:"type:text"`
	UpdatedAt time.Time
}

// RecordStagedFiles adds files to what was staged to a node for a model.
func (r *NodeRegistry) RecordStagedFiles(ctx context.Context, nodeID, model string, files []string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Create the row first, then take it: two frontends that stage the
		// same model must not lose each other's files.
		row := NodeStagedModel{NodeID: nodeID, ModelName: model}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		query := tx.Where("node_id = ? AND model_name = ?", nodeID, model)
		if tx.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Take(&row).Error; err != nil {
			return err
		}
		all := slices.Clone(files)
		if row.Files != "" {
			all = append(all, strings.Split(row.Files, "\n")...)
		}
		slices.Sort(all)
		joined := strings.Join(slices.Compact(all), "\n")
		if joined == row.Files {
			return nil
		}
		return tx.Model(&NodeStagedModel{}).Where("node_id = ? AND model_name = ?", nodeID, model).
			Updates(map[string]any{"files": joined, "updated_at": time.Now()}).Error
	})
}

// StagedFiles returns what was staged to a node, by model.
func (r *NodeRegistry) StagedFiles(ctx context.Context, nodeID string) (map[string][]string, error) {
	var rows []NodeStagedModel
	if err := r.db.WithContext(ctx).Where("node_id = ?", nodeID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(rows))
	for _, row := range rows {
		out[row.ModelName] = strings.Split(row.Files, "\n")
	}
	return out, nil
}

// olderWorkerGone is how long an older node must have been offline before it
// no longer counts.
const olderWorkerGone = 24 * time.Hour

// HasOlderWorkers reports that a backend node other than exceptID writes no
// presence file. Such a node could share the models directory of exceptID
// unnoticed, so exceptID must delete nothing. A pending node counts for
// nothing: it was never given a model. An offline node counts until it has
// been silent for a day, because it can come back.
func (r *NodeRegistry) HasOlderWorkers(ctx context.Context, exceptID string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id <> ? AND (node_type = ? OR node_type = '') AND status <> ?", exceptID, NodeTypeBackend, StatusPending).
		Where("reclaim_protocol IS NULL OR reclaim_protocol < ?", workerctl.ReclaimProtocol).
		Where("NOT (status = ? AND last_heartbeat < ?)", StatusOffline, time.Now().Add(-olderWorkerGone)).
		Count(&n).Error
	return n > 0, err
}

// SetReclaimProtocol records what a heartbeat reports. It writes only a change.
func (r *NodeRegistry) SetReclaimProtocol(ctx context.Context, nodeID string, protocol int) error {
	return r.db.WithContext(ctx).Model(&BackendNode{}).
		Where("id = ? AND (reclaim_protocol IS NULL OR reclaim_protocol <> ?)", nodeID, protocol).
		Update("reclaim_protocol", protocol).Error
}

// ReclaimOverrideOf decodes the override stored on a node.
func ReclaimOverrideOf(n *BackendNode) *workerctl.ReclaimOverride {
	out := &workerctl.ReclaimOverride{}
	if n.ReclaimOverride != "" {
		if err := json.Unmarshal([]byte(n.ReclaimOverride), out); err != nil {
			return &workerctl.ReclaimOverride{}
		}
	}
	return out
}

// UpdateReclaimOverride changes the override of a node and gives it the next
// revision. Changes made through two frontends at once are both kept.
func (r *NodeRegistry) UpdateReclaimOverride(ctx context.Context, nodeID string, change func(*workerctl.ReclaimOverride)) (*workerctl.ReclaimOverride, error) {
	for range 10 {
		node, err := r.Get(ctx, nodeID)
		if err != nil {
			return nil, err
		}
		next := ReclaimOverrideOf(node)
		change(next)
		next.Revision++
		data, err := json.Marshal(next)
		if err != nil {
			return nil, err
		}
		res := r.db.WithContext(ctx).Model(&BackendNode{}).
			Where("id = ? AND COALESCE(reclaim_override, '') = ?", nodeID, node.ReclaimOverride).
			Update("reclaim_override", string(data))
		if res.Error != nil {
			return nil, fmt.Errorf("storing the storage reclaim override of node %s: %w", nodeID, res.Error)
		}
		if res.RowsAffected > 0 {
			return next, nil
		}
	}
	return nil, errors.New("the storage reclaim override keeps changing, try again")
}
