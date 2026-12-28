package application

import (
	"path/filepath"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// configureBackendLogs stores the logs of the backends and the records of their
// processes under the data directory, or stops doing so, as the settings say. A
// directory that cannot be used does not stop the server: the logs stay in
// memory, and the API says that they are not stored.
//
// Distributed state: documented per-instance. Each frontend stores the output of
// the backends that it started itself, on its own disk.
func (a *Application) configureBackendLogs() {
	cfg := a.applicationConfig
	persist := model.LogPersistence{
		Enabled:       !cfg.BackendLogs.PersistDisabled,
		MaxSizeMB:     cfg.BackendLogs.MaxSizeMB,
		RetentionDays: cfg.BackendLogs.RetentionDays,
	}
	if cfg.DataPath != "" {
		persist.Dir = filepath.Join(cfg.DataPath, "backend-logs")
	}
	if err := a.modelLoader.BackendLogs().SetPersistence(persist); err != nil {
		xlog.Warn("The backend logs are kept in memory only: a restart loses them", "error", err)
	}
}
