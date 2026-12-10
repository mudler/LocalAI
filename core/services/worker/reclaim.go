package worker

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/collectors"
	"github.com/mudler/LocalAI/core/services/reclaim/stagedcollector"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/xlog"
)

// reclaimSettings are the staging settings as the operator wrote them.
func (c Config) reclaimSettings() reclaim.Settings {
	return reclaim.Settings{
		Enabled: c.ReclaimStagingEnabled,
		MaxSize: c.ReclaimStagingMaxSize,
		MinFree: c.ReclaimStagingMinFree,
		TTL:     c.ReclaimStagingTTL,
		Policy:  c.ReclaimStagingPolicy,
	}
}

// modelsReclaimSettings are the staged models settings as the operator wrote
// them.
func (c Config) modelsReclaimSettings() reclaim.Settings {
	return reclaim.Settings{
		Enabled: c.ReclaimModelsEnabled,
		MaxSize: c.ReclaimModelsMaxSize,
		MinFree: c.ReclaimModelsMinFree,
		TTL:     c.ReclaimModelsTTL,
		Policy:  c.ReclaimModelsPolicy,
	}
}

// newStagedModels builds the record and the reclaim of the models staged to
// this worker. The record is kept with the category off too, so that a worker
// that switches it on knows the files it received before.
func (c Config) newStagedModels(nodeID string, query func(context.Context, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error), busy func(string) bool) (*stagedcollector.Store, error) {
	o := stagedcollector.Options{
		ModelsRoot: c.ModelsPath,
		StatePath:  filepath.Join(c.dataDir(), "staged-models.json"),
		NodeID:     nodeID,
		Query:      query,
		Busy:       busy,
		Settings:   c.modelsReclaimSettings(),
		Interval:   c.ReclaimInterval,
	}
	if c.StorageURL != "" {
		o.CacheRoot = filepath.Join(c.ModelsPath, "..", "cache")
	}
	return stagedcollector.New(o)
}

// validateReclaim refuses a bad storage reclaim value at start. The messages
// come from the reclaim package, the same ones the frontend gives.
func (c Config) validateReclaim() error {
	if c.ReclaimInterval != 0 {
		if err := reclaim.ValidateInterval(c.ReclaimInterval); err != nil {
			return fmt.Errorf("invalid --reclaim-interval: %w", err)
		}
	}
	if err := c.reclaimSettings().Validate(reclaim.CategoryStaging); err != nil {
		return fmt.Errorf("invalid storage reclaim setting: %w", err)
	}
	if err := c.modelsReclaimSettings().Validate(reclaim.CategoryModels); err != nil {
		return fmt.Errorf("invalid storage reclaim setting: %w", err)
	}
	return nil
}

// outputSweepTTL is the age after which the sweep of stale output files
// removes a file. When reclaim of the staging category is on, it is the time
// to live of that category. Otherwise, and when that time to live is switched
// off with 0, it is 0, which makes the sweep use its default of 6 hours: the
// sweep is a safety net and keeps running.
func (c Config) outputSweepTTL() time.Duration {
	if !c.ReclaimStagingEnabled {
		return 0
	}
	_, limits, err := c.reclaimSettings().Resolve(reclaim.CategoryStaging)
	if err != nil {
		return 0
	}
	return sweepAge(limits.TTL)
}

// sweepAge keeps the sweep from removing a file younger than the grace period
// of the reclaim collectors, whatever time to live it is given. A time to live
// of 0 stays 0, which selects the default of the sweep.
func sweepAge(ttl time.Duration) time.Duration {
	if ttl > 0 {
		return max(ttl, collectors.DefaultGracePeriod)
	}
	return ttl
}

// workerReclaimSource gives the enforcer of a worker its fixed settings. A
// worker has no settings page: the flags are read once at start. Only the
// staging category exists on a worker, so the others read as switched off.
type workerReclaimSource struct {
	interval time.Duration
	staging  reclaim.Settings
}

func (s workerReclaimSource) Interval() time.Duration { return s.interval }

func (s workerReclaimSource) Settings(c reclaim.Category) reclaim.Settings {
	if c == reclaim.CategoryStaging {
		return s.staging
	}
	return reclaim.Settings{}
}

// newStagingEnforcer builds the enforcer of the staging category over dirs,
// the directories the sweep of stale output files covers.
func (c Config) newStagingEnforcer(dirs []string) *reclaim.Enforcer {
	enf := reclaim.NewEnforcer(workerReclaimSource{interval: c.ReclaimInterval, staging: c.reclaimSettings()})
	enf.Register(collectors.NewStaging(dirs))
	return enf
}

// stagingDirsOverlap refuses staging directories that are, hold or lie inside
// the models directory, or that are the home directory or the file system
// root. The collector deletes old output files it finds in them.
func (c Config) stagingDirsOverlap(dirs []string) error {
	reserved := append([]collectors.Reserved{{Name: "models path", Path: c.ModelsPath}}, collectors.ReservedHome()...)
	for _, d := range dirs {
		if err := collectors.CheckNoOverlap(d, reserved...); err != nil {
			return err
		}
	}
	return nil
}

// startStagingReclaim starts the enforcer of the staging category when the
// operator switched it on, and returns the function that stops it. Without
// the switch nothing starts and the stop function does nothing.
func (c Config) startStagingReclaim(ctx context.Context, dirs []string) (stop func()) {
	if !c.ReclaimStagingEnabled {
		return func() {}
	}
	if err := c.stagingDirsOverlap(dirs); err != nil {
		xlog.Error("Storage reclaim of staged output files is not available: " + err.Error())
		return func() {}
	}
	enf := c.newStagingEnforcer(dirs)
	enf.Start(ctx)
	xlog.Info("Storage reclaim of staged output files started", "dirs", dirs)
	return enf.Stop
}
