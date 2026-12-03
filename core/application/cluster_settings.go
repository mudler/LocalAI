package application

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/xlog"
)

// ClusterSettings returns the shared settings of a distributed cluster (the
// memory settings and the other cluster-wide runtime settings), or nil in
// standalone mode (where runtime_settings.json holds them).
func (a *Application) ClusterSettings() *clustersettings.Service {
	return a.clusterSettings
}

// startClusterSettings makes the memory settings and the cluster-wide runtime
// settings (config.ClusterSettingKeys) shared: stored in the database,
// replicated over the bus, and put into effect on every frontend. The
// frontend's env (and, once, its settings file) only seeds the store.
// Without it the frontend keeps its local settings, as in standalone mode,
// and says so.
func (a *Application) startClusterSettings(ctx context.Context) {
	store, err := clustersettings.NewDBStore(a.distributedDB())
	if err != nil {
		xlog.Error("settings will not be shared between frontends: could not prepare the store", "error", err)
		return
	}
	if err := a.StartClusterSettings(ctx, a.distributed.Broadcaster, store); err != nil {
		xlog.Error("settings will not be shared between frontends", "error", err)
	}
}

// StartClusterSettings attaches the shared settings on bus and store to this
// frontend: it applies the stored documents, seeds the store from this
// frontend's env (and moves the cluster-wide settings of its file into it,
// once), and from then on routes the cluster keys of POST /api/settings to
// the store. Distributed startup calls it; tests call it with a fake bus.
func (a *Application) StartClusterSettings(ctx context.Context, bus messaging.Broadcaster, store *clustersettings.DBStore) error {
	svc, err := clustersettings.New(ctx, clustersettings.Options{
		Bus:          bus,
		Store:        store,
		Apply:        a.applyClusterMemoryDocument,
		ApplyRuntime: a.applyClusterRuntimeDocument,
	})
	if err != nil {
		return err
	}
	envCfg := a.startupConfig
	if envCfg == nil {
		envCfg = a.ApplicationConfig()
	}
	if seeded, err := svc.Seed(ctx, config.EnvMemorySettings(envCfg), "env"); err != nil {
		xlog.Warn("could not seed the cluster memory settings from the environment", "error", err)
	} else if seeded {
		xlog.Info("Stored this frontend's memory settings from the environment in the cluster settings")
	}
	if _, rev := svc.Memory(); rev == 0 {
		// No document yet: run the defaults, as every other frontend does.
		a.applyClusterMemoryDocument(config.RuntimeSettings{})
	}
	a.seedClusterRuntimeSettings(ctx, svc, envCfg)
	a.clusterSettings = svc
	if a.distributed != nil && a.distributed.Registry != nil {
		a.distributed.Registry.SetMemoryPolicy(a.ClusterMemoryPolicy)
	}
	return nil
}

// ClusterMemoryPolicy is the memory policy the workers of the cluster run
// with, before per-node values: the memory settings in force on this
// frontend, which in distributed mode are the stored cluster settings.
func (a *Application) ClusterMemoryPolicy() nodes.MemoryPolicy {
	var stated []string
	if a.clusterSettings != nil {
		doc, _ := a.clusterSettings.Memory()
		stated = doc.SetKeys()
	}
	return nodes.MemoryPolicyFromConfig(a.ApplicationConfig(), stated)
}

func (a *Application) stopClusterSettings() {
	if a.clusterSettings != nil {
		if err := a.clusterSettings.Close(); err != nil {
			xlog.Warn("closing the cluster memory settings", "error", err)
		}
	}
}

// applyClusterMemoryDocument puts the memory settings document of the
// cluster into effect on this frontend. A setting the document does not hold
// takes its default, not the value of this frontend's file or env, so every
// frontend runs the same settings.
func (a *Application) applyClusterMemoryDocument(doc config.RuntimeSettings) {
	a.applyClusterMemorySettings(config.MemorySettingsWithDefaults(doc))
}

// applyClusterMemorySettings puts memory settings into effect on this
// frontend, like a POST /api/settings of those keys.
func (a *Application) applyClusterMemorySettings(rs config.RuntimeSettings) {
	cfg := a.ApplicationConfig()
	watchdogChanged := cfg.ApplyRuntimeSettings(&rs)
	a.modelLoader.SetModelSwap(cfg.ModelSwapEnabled())
	a.modelLoader.SetLRUEvictionRetrySettings(cfg.LRUEvictionMaxRetries, cfg.LRUEvictionRetryInterval)
	if wd := a.modelLoader.GetWatchDog(); wd != nil {
		wd.SetForceEvictionWhenBusy(cfg.ForceEvictionWhenBusy)
		wd.SetSizeAwareEviction(cfg.SizeAwareEviction)
	}
	// The workers get the disk prompt cache settings over their control verbs.
	a.kickPromptCache()
	if !watchdogChanged || !a.watchdogReady.Load() {
		return
	}
	var err error
	if cfg.WatchdogShouldRun() {
		err = a.RestartWatchdog()
	} else {
		err = a.StopWatchdog()
	}
	if err != nil {
		xlog.Error("applying the cluster memory settings to the watchdog", "error", err)
	}
}

// UpdateMemorySettings stores and applies memory settings (only the memory
// keys of patch): in the cluster store in distributed mode, in this
// frontend's runtime_settings.json otherwise. It is the path of the
// assistant tool; POST /api/settings does the same in its own handler.
func (a *Application) UpdateMemorySettings(ctx context.Context, patch config.RuntimeSettings, by string) error {
	patch, _ = config.SplitMemorySettings(patch)
	if patch.IsEmpty() {
		return errors.New("no memory setting to change")
	}
	if err := config.ValidateMemorySettings(patch); err != nil {
		return err
	}
	if a.clusterSettings != nil {
		_, _, err := a.clusterSettings.UpdateMemory(ctx, patch, nil, by)
		return err
	}
	cfg := a.ApplicationConfig()
	if cfg.DynamicConfigsDir != "" {
		persisted, err := cfg.ReadPersistedSettings()
		if err != nil {
			return err
		}
		persisted.MergeNonNil(patch)
		if err := cfg.WritePersistedSettings(persisted); err != nil {
			return err
		}
	}
	a.applyClusterMemorySettings(patch)
	return nil
}

// seedClusterRuntimeSettings offers this frontend's env and the cluster-wide
// settings of its runtime_settings.json to the cluster runtime document, and
// then takes those settings out of the file: the document is their home.
func (a *Application) seedClusterRuntimeSettings(ctx context.Context, svc *clustersettings.Service, envCfg *config.ApplicationConfig) {
	cfg := a.ApplicationConfig()
	var file config.RuntimeSettings
	if cfg.DynamicConfigsDir != "" {
		persisted, err := cfg.ReadPersistedSettings()
		if err != nil {
			xlog.Warn("could not read runtime_settings.json for the cluster settings", "error", err)
		}
		file, _ = config.SplitClusterSettings(persisted)
	}
	seeded, err := svc.SeedRuntime(ctx, config.EnvClusterSettings(envCfg), file, "frontend start")
	if err != nil {
		xlog.Warn("could not seed the cluster runtime settings", "error", err)
		return
	}
	if seeded {
		xlog.Info("Stored this frontend's runtime settings in the cluster settings")
	}
	if _, rev := svc.Runtime(); rev == 0 || file.IsEmpty() {
		return
	}
	if err := cfg.RetireClusterSettingsFromFile(); err != nil {
		xlog.Warn("could not move the cluster-wide settings out of runtime_settings.json", "error", err)
		return
	}
	xlog.Info("Moved the cluster-wide settings of runtime_settings.json to the cluster settings; the old file is kept as runtime_settings.json.pre-cluster", "keys", file.SetKeys())
}

// applyClusterRuntimeDocument puts the cluster runtime document into effect
// on this frontend. Only the settings that changed since the last document
// are applied, so their services restart only when they must. A security
// setting that this frontend's env or flags set to a stricter value keeps
// that value here: the environment of a frontend is a floor the cluster
// cannot lower.
func (a *Application) applyClusterRuntimeDocument(doc config.RuntimeSettings) {
	envCfg := a.startupConfig
	if envCfg == nil {
		envCfg = a.ApplicationConfig()
	}
	if floor := config.StricterSettings(config.EnvClusterSettings(envCfg), doc); !floor.IsEmpty() {
		xlog.Warn("This frontend's environment is stricter than the cluster settings; the environment applies here", "keys", floor.SetKeys())
		doc.MergeNonNil(floor)
	}
	changed := config.ChangedSettings(a.clusterRuntimeApplied, doc)
	a.clusterRuntimeApplied = doc
	if err := a.ApplicationConfig().WriteClusterSettingsCache(doc); err != nil {
		xlog.Warn("could not cache the cluster settings", "error", err)
	}
	if changed.IsEmpty() {
		return
	}
	if _, err := a.applyLiveSettings(changed, a.CaptureLiveSettingsBaseline(), a.watchdogReady.Load()); err != nil {
		xlog.Error("applying the cluster settings", "error", err)
	}
}

// UpdateClusterSettings stores the cluster-wide runtime settings of patch
// (config.ClusterSettingKeys) for every frontend, at revision expected when
// it is set. It returns the new revision. Only for distributed mode; in
// standalone mode the caller writes runtime_settings.json.
func (a *Application) UpdateClusterSettings(ctx context.Context, patch config.RuntimeSettings, expected *int64, by string) (int64, error) {
	if a.clusterSettings == nil {
		return 0, errors.New("the cluster settings are not available")
	}
	_, rev, err := a.clusterSettings.UpdateRuntime(ctx, patch, expected, by)
	return rev, err
}

// UpdateRuntimeSettings stores and applies a settings patch from a place
// other than POST /api/settings (an assistant tool, an add-on host page):
// its cluster-wide settings go to the cluster document in distributed mode,
// the rest to this frontend's runtime_settings.json.
func (a *Application) UpdateRuntimeSettings(ctx context.Context, patch config.RuntimeSettings, by string) error {
	if a.clusterSettings != nil {
		memory, rest := config.SplitMemorySettings(patch)
		if !memory.IsEmpty() {
			if err := a.UpdateMemorySettings(ctx, memory, by); err != nil {
				return err
			}
		}
		cluster, local := config.SplitClusterSettings(rest)
		if !cluster.IsEmpty() {
			if _, err := a.UpdateClusterSettings(ctx, cluster, nil, by); err != nil {
				return err
			}
		}
		patch = local
		if patch.IsEmpty() {
			return nil
		}
	}
	cfg := a.ApplicationConfig()
	base := a.CaptureLiveSettingsBaseline()
	if cfg.DynamicConfigsDir != "" {
		persisted, err := cfg.ReadPersistedSettings()
		if err != nil {
			return err
		}
		persisted.MergeNonNil(patch)
		if err := cfg.WritePersistedSettings(persisted); err != nil {
			return err
		}
	}
	_, err := a.ApplyLiveSettings(patch, base)
	return err
}
