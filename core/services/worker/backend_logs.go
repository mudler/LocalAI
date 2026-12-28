package worker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// openBackendLogs stores the logs of the backends and the records of their
// processes. The directory has the name of the node, because the workers and the
// server of one machine, or of a shared volume, can have the same data directory.
func (cfg *Config) openBackendLogs(logs *model.BackendLogStore) {
	name := sha256.Sum256([]byte(cfg.nodeName()))
	if err := logs.SetPersistence(model.LogPersistence{
		Enabled:       cfg.BackendLogsPersist,
		Dir:           filepath.Join(cmp.Or(cfg.DataPath, cfg.dataDir()), "worker-backend-logs", hex.EncodeToString(name[:8])),
		MaxSizeMB:     cfg.BackendLogsMaxSizeMB,
		RetentionDays: cfg.BackendLogsRetentionDays,
	}); err != nil {
		xlog.Warn("The backend logs are kept in memory only: a restart loses them", "error", err)
	}
}

// runReporter adds the records of the backend processes to the heartbeat: when
// one changed since the last heartbeat that arrived, and now and then in between,
// because the frontend can lose a report. Heartbeats run one at a time.
type runReporter struct {
	logs    *model.BackendLogStore
	version atomic.Int64

	sent   int64
	sentAt time.Time
}

func newRunReporter(logs *model.BackendLogStore) *runReporter {
	r := &runReporter{logs: logs}
	r.version.Store(1)
	logs.OnRunsChanged(func() { r.version.Add(1) })
	return r
}

// wrap returns send with the records in the body when they are due.
func (r *runReporter) wrap(send func(context.Context, map[string]any) error) func(context.Context, map[string]any) error {
	return func(ctx context.Context, body map[string]any) error {
		version := r.version.Load()
		if version == r.sent && time.Since(r.sentAt) < nodes.BackendRunsResend {
			return send(ctx, body)
		}
		runs := r.logs.Runs()
		// Never nil: an empty list says that there are no records, and null says nothing.
		body["backend_runs"] = append([]model.BackendRun{}, runs[:min(len(runs), nodes.MaxReportedRuns)]...)
		err := send(ctx, body)
		if err == nil {
			r.sent, r.sentAt = version, time.Now()
		}
		return err
	}
}
