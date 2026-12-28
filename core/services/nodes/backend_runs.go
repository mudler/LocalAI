package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/utils"
)

const (
	// MaxReportedRuns is how many process records a worker reports.
	MaxReportedRuns = 100
	// BackendRunsResend is how often a worker reports its records again when
	// none changed. A report much older than this is not the state of now.
	BackendRunsResend = 10 * time.Minute
)

// NodeBackendRuns is the last report of a worker about its backend processes.
// One row per worker, replaced by every report, so that every frontend shows
// the same state, and shows it when the worker is gone.
type NodeBackendRuns struct {
	NodeID string `gorm:"primaryKey;size:36"`
	// Runs is the JSON of []model.BackendRun, the newest first.
	Runs string `gorm:"type:text"`
	// Dismissed is the JSON of the IDs that an administrator put aside.
	Dismissed  string `gorm:"type:text"`
	ReportedAt time.Time
}

// TableName is the table of the reports.
func (NodeBackendRuns) TableName() string { return "node_backend_runs" }

// ReportedRuns is the decoded report of one worker.
type ReportedRuns struct {
	Runs       []model.BackendRun
	ReportedAt time.Time
}

// SetBackendRuns stores the report of a worker. The report replaces the last
// one: a worker that lost its records has none.
func (r *NodeRegistry) SetBackendRuns(ctx context.Context, nodeID string, runs []model.BackendRun) error {
	runs = slices.Clone(runs[:min(len(runs), MaxReportedRuns)])
	for i := range runs {
		// The columns hold what a worker sends, so it does not choose their size.
		for _, field := range []*string{&runs[i].ID, &runs[i].Process, &runs[i].Model, &runs[i].Backend, &runs[i].Signal} {
			*field = utils.TruncateUTF8(*field, 512)
		}
		runs[i].Status = model.RunStatus(utils.TruncateUTF8(string(runs[i].Status), 32))
		runs[i].StopReason = model.StopReason(utils.TruncateUTF8(string(runs[i].StopReason), 32))
		runs[i].Dismissed = false
	}
	data, err := json.Marshal(runs)
	if err != nil {
		return err
	}
	row := NodeBackendRuns{NodeID: nodeID, Runs: string(data), ReportedAt: time.Now().UTC()}
	if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"runs", "reported_at"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("storing the backend processes of node %s: %w", nodeID, err)
	}
	return nil
}

// BackendRuns returns the reports of every worker, by node ID.
func (r *NodeRegistry) BackendRuns(ctx context.Context) (map[string]ReportedRuns, error) {
	var rows []NodeBackendRuns
	if err := r.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("listing the backend processes of the nodes: %w", err)
	}
	out := make(map[string]ReportedRuns, len(rows))
	for _, row := range rows {
		runs, dismissed, err := row.decode()
		if err != nil {
			return nil, err
		}
		for i := range runs {
			runs[i].Dismissed = slices.Contains(dismissed, runs[i].ID)
		}
		out[row.NodeID] = ReportedRuns{Runs: runs, ReportedAt: row.ReportedAt}
	}
	return out, nil
}

// DismissBackendRun puts a crash of a worker aside, for every frontend.
func (r *NodeRegistry) DismissBackendRun(ctx context.Context, nodeID, runID string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx
		if tx.Name() == "postgres" {
			q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row NodeBackendRuns
		err := q.Where("node_id = ?", nodeID).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.ErrRunNotFound
		}
		if err != nil {
			return fmt.Errorf("reading the backend processes of node %s: %w", nodeID, err)
		}
		runs, dismissed, err := row.decode()
		if err != nil {
			return err
		}
		known := func(id string) bool {
			return slices.ContainsFunc(runs, func(run model.BackendRun) bool { return run.ID == id && run.Status == model.RunCrashed })
		}
		if !known(runID) {
			return model.ErrRunNotFound
		}
		if slices.Contains(dismissed, runID) {
			return nil
		}
		dismissed = append(slices.DeleteFunc(dismissed, func(id string) bool { return !known(id) }), runID)
		data, err := json.Marshal(dismissed)
		if err != nil {
			return err
		}
		return tx.Model(&NodeBackendRuns{}).Where("node_id = ?", nodeID).Update("dismissed", string(data)).Error
	})
}

func (row NodeBackendRuns) decode() (runs []model.BackendRun, dismissed []string, err error) {
	if row.Runs != "" {
		err = json.Unmarshal([]byte(row.Runs), &runs)
	}
	if err == nil && row.Dismissed != "" {
		err = json.Unmarshal([]byte(row.Dismissed), &dismissed)
	}
	if err != nil {
		err = fmt.Errorf("reading the backend processes of node %s: %w", row.NodeID, err)
	}
	return runs, dismissed, err
}
