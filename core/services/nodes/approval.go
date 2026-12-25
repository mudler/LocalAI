package nodes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// The approval of a node is the approved_at column, and nothing else. The
// status column says whether the node is reachable now: it changes when the
// worker stops, restarts, drains or misses heartbeats, and none of those says
// anything about whether an admin let the node in.
//
// The rule that every writer of the status keeps: a node with no approval has
// the status pending, and no other. The scheduler and the routers select on
// the status, so that rule is what keeps work away from such a node.

// ErrNodeNotApproved is returned when a status is asked for a node that no
// admin approved. Such a node stays pending.
var ErrNodeNotApproved = errors.New("node is not approved")

// approvedClause selects the nodes that were approved.
const approvedClause = "approved_at IS NOT NULL"

// AwaitsApproval reports that the node was not approved: it gets no work, no
// tunnel and no credential of the cluster. Read it where a node is given any
// of those, and not the status alone.
func (n *BackendNode) AwaitsApproval() bool {
	return n == nil || n.ApprovedAt == nil || n.Status == StatusPending
}

// nodeTypeOf is the type of a node, where an empty type is a backend node.
func nodeTypeOf(n *BackendNode) string {
	if n.NodeType == "" {
		return NodeTypeBackend
	}
	return n.NodeType
}

// unwritten says why a status write that is limited to approved nodes changed
// no row: the node does not exist, or it waits for approval.
func (r *NodeRegistry) unwritten(ctx context.Context, nodeID string) error {
	var n int64
	if err := r.db.WithContext(ctx).Model(&BackendNode{}).Where("id = ?", nodeID).Count(&n).Error; err != nil {
		return fmt.Errorf("checking node %s: %w", nodeID, err)
	}
	if n == 0 {
		return fmt.Errorf("node %s not found", nodeID)
	}
	return fmt.Errorf("node %s: %w", nodeID, ErrNodeNotApproved)
}

// backfillNodeApprovals gives an approval record to the rows that were written
// before the column existed, where the status was the only record.
//
// A node that serves (healthy, unhealthy or draining) keeps serving. A pending
// node stays pending. An offline node says nothing by its status, because a
// node that waited for approval became offline when its worker stopped. Such a
// node is approved only when the database shows that it was let in before:
// models were staged to it, requests were measured on it, or it joined with a
// join token that approves at once. Without any of those it waits for approval
// again, and a frontend that approves nodes at once does so at its next
// registration.
//
// It changes nothing on a database where every row has its record, so it runs
// at every start.
func backfillNodeApprovals(db *gorm.DB) error {
	now := time.Now()
	if err := db.Model(&BackendNode{}).
		Where("approved_at IS NULL AND status IN ?", []string{StatusHealthy, StatusUnhealthy, StatusDraining}).
		Update("approved_at", now).Error; err != nil {
		return err
	}
	var rest []BackendNode
	if err := db.Select("id", "name", "status", "join_token_id").
		Where("approved_at IS NULL AND status <> ?", StatusPending).Find(&rest).Error; err != nil {
		return err
	}
	for _, n := range rest {
		served, err := servedBefore(db, &n)
		if err != nil {
			return err
		}
		if n.Status == StatusOffline && served {
			if err := db.Model(&BackendNode{}).Where("id = ?", n.ID).Update("approved_at", now).Error; err != nil {
				return err
			}
			continue
		}
		if err := db.Model(&BackendNode{}).Where("id = ?", n.ID).Update("status", StatusPending).Error; err != nil {
			return err
		}
		xlog.Warn("This node has no record of an approval and waits for one: approve it on the Nodes page",
			"node", n.Name, "id", n.ID, "status", n.Status)
	}
	return nil
}

// servedBefore reports that the database holds something that only a node
// that was let in has.
func servedBefore(db *gorm.DB, n *BackendNode) (bool, error) {
	var count int64
	if err := db.Model(&NodeStagedModel{}).Where("node_id = ?", n.ID).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	m := db.Migrator()
	// The tables of the join tokens and of the worker history belong to other
	// packages, and a database may not have them.
	if n.JoinTokenID != "" && m.HasTable("join_tokens") {
		if err := db.Table("join_tokens").Where("id = ? AND auto_approve = ?", n.JoinTokenID, true).Count(&count).Error; err != nil {
			return false, err
		}
		if count > 0 {
			return true, nil
		}
	}
	for _, table := range []string{"worker_history_days", "worker_history_intervals"} {
		if !m.HasTable(table) {
			continue
		}
		if err := db.Table(table).Where("node_id = ? AND requests > 0", n.ID).Count(&count).Error; err != nil {
			return false, err
		}
		if count > 0 {
			return true, nil
		}
	}
	return false, nil
}
