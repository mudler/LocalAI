package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"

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
	return a.clusterSettings.Load()
}

// ErrClusterSettingsUnavailable is returned for a change of a cluster
// setting in distributed mode while this frontend has not attached the
// cluster settings yet (the database was not reachable at start): a change
// saved to the frontend's own file would apply to this frontend only.
var ErrClusterSettingsUnavailable = errors.New("the cluster settings are not available yet; retry when the database is reachable")

// ClusterSettingsPending reports whether this frontend runs in distributed
// mode without its cluster settings attached yet.
func (a *Application) ClusterSettingsPending() bool {
	return a.ApplicationConfig().Distributed.Enabled && a.ClusterSettings() == nil
}

const (
	clusterSettingsRetryBase = time.Second
	clusterSettingsRetryMax  = time.Minute
)

// startClusterSettings makes the memory settings and the cluster-wide runtime
// settings (config.ClusterSettingKeys) shared: stored in the database,
// replicated over the bus, and put into effect on every frontend. The
// frontend's env (and, once, its settings file) only seeds the store.
// Without it the frontend keeps its local settings, as in standalone mode,
// and says so.
func (a *Application) startClusterSettings(ctx context.Context) {
	a.retryClusterSettings(ctx, func(ctx context.Context) error {
		store, err := clustersettings.NewDBStore(a.distributedDB())
		if err != nil {
			return fmt.Errorf("preparing the store: %w", err)
		}
		return a.StartClusterSettings(ctx, a.distributed.Broadcaster, store)
	}, clusterSettingsRetryBase)
}

// retryClusterSettings runs attempt now and, while it fails, again in the
// background with a growing delay (from base up to a minute) until it
// succeeds or ctx ends. Until then the frontend runs with its cached
// cluster settings and refuses changes of cluster settings.
func (a *Application) retryClusterSettings(ctx context.Context, attempt func(context.Context) error, base time.Duration) {
	err := attempt(ctx)
	if err == nil {
		return
	}
	xlog.Error("settings are not shared between frontends yet; retrying", "error", err)
	go func() {
		delay := base
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			err := attempt(ctx)
			if err == nil {
				xlog.Info("settings are shared between frontends now")
				return
			}
			xlog.Warn("settings are not shared between frontends yet; retrying", "error", err, "in", delay)
			delay = min(2*delay, clusterSettingsRetryMax)
		}
	}()
}

// StartClusterSettings attaches the shared settings on bus and store to this
// frontend: it applies the stored documents, seeds the store from this
// frontend's env (and moves the cluster-wide settings of its file into it,
// once), and from then on routes the cluster keys of POST /api/settings to
// the store. Distributed startup calls it; tests call it with a fake bus.
func (a *Application) StartClusterSettings(ctx context.Context, bus messaging.Broadcaster, store *clustersettings.DBStore) error {
	// Decide before the stored document is applied (and cached) whether
	// this is the frontend's first start in the cluster.
	firstJoin := !a.ApplicationConfig().HasClusterSettingsCache()
	// What is in force now, so the first document applies only what it
	// changes.
	a.clusterRuntimeReady.Store(false)
	a.clusterRuntimeApplied, _ = config.SplitClusterSettings(a.ApplicationConfig().ToRuntimeSettings())
	a.clusterRuntimeApplied = a.withoutAddonOwnerSettings(a.clusterRuntimeApplied)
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
		_ = svc.Close()
		return fmt.Errorf("seeding the cluster memory settings: %w", err)
	} else if seeded {
		xlog.Info("Stored this frontend's memory settings from the environment in the cluster settings")
	}
	if _, rev := svc.Memory(); rev == 0 {
		a.runClusterStartHook("memory")
		// No document yet: run the defaults, as every other frontend does.
		// Reapply runs in order with the bus, so a document that arrived
		// meanwhile is applied instead of the defaults.
		svc.Reapply(clustersettings.MemoryKey)
	}
	if err := a.seedClusterRuntimeSettings(ctx, svc, firstJoin); err != nil {
		// Nothing of the cluster document was applied or cached yet: the
		// frontend keeps its own settings, and the next attempt offers
		// them again.
		_ = svc.Close()
		return err
	}
	// Apply the document now (with no document yet, the env values and
	// defaults, as every other frontend runs, not this frontend's file).
	// Reapply runs in order with the bus: a document that arrives from now
	// on is applied after this one, never before it.
	a.clusterRuntimeReady.Store(true)
	a.runClusterStartHook("runtime")
	svc.Reapply(clustersettings.RuntimeKey)
	if ctx.Err() != nil {
		// The frontend stopped while this attempt ran.
		_ = svc.Close()
		return ctx.Err()
	}
	a.clusterSettings.Store(svc)
	if a.distributed != nil && a.distributed.Registry != nil {
		a.distributed.Registry.SetMemoryPolicy(a.ClusterMemoryPolicy)
	}
	return nil
}

func (a *Application) runClusterStartHook(stage string) {
	if a.clusterStartHook != nil {
		a.clusterStartHook(stage)
	}
}

// ClusterMemoryPolicy is the memory policy the workers of the cluster run
// with, before per-node values: the memory settings in force on this
// frontend, which in distributed mode are the stored cluster settings.
func (a *Application) ClusterMemoryPolicy() nodes.MemoryPolicy {
	var stated []string
	if cs := a.ClusterSettings(); cs != nil {
		doc, _ := cs.Memory()
		stated = doc.SetKeys()
	}
	return nodes.MemoryPolicyFromConfig(a.ApplicationConfig(), stated)
}

func (a *Application) stopClusterSettings() {
	if cs := a.ClusterSettings(); cs != nil {
		if err := cs.Close(); err != nil {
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
		wd.SetVRAMRequirementEviction(cfg.VRAMRequirementEviction)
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
	if err := a.CheckPromptCacheCluster(ctx, patch); err != nil {
		return err
	}
	if cs := a.ClusterSettings(); cs != nil {
		_, _, err := cs.UpdateMemory(ctx, patch, nil, by)
		return err
	}
	if a.ClusterSettingsPending() {
		return ErrClusterSettingsUnavailable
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

// seedClusterRuntimeSettings offers this frontend's env, and at its first
// start in a cluster the cluster-wide settings of its runtime_settings.json,
// to the cluster runtime document. The file is left as it is, so a rollback
// to a version without cluster settings still finds them; in distributed
// mode its cluster keys are ignored. A frontend has joined once it holds a
// cache of the document: from then on the file is not offered again, or a
// stricter value an administrator has since loosened in Settings (or an API
// key removed since) would come back at every restart. When the store holds
// no document (a new or emptied database), a frontend that has joined
// before offers its cache instead: the last document it applied.
func (a *Application) seedClusterRuntimeSettings(ctx context.Context, svc *clustersettings.Service, firstJoin bool) error {
	cfg := a.ApplicationConfig()
	var file config.RuntimeSettings
	switch {
	case cfg.DynamicConfigsDir == "":
	case firstJoin:
		persisted, err := cfg.ReadPersistedSettings()
		if err != nil {
			return fmt.Errorf("reading runtime_settings.json for the cluster settings: %w", err)
		}
		file, _ = config.SplitClusterSettings(persisted)
	default:
		if _, rev := svc.Runtime(); rev == 0 {
			cached, err := cfg.ReadClusterSettingsCache()
			if err != nil {
				return fmt.Errorf("reading the cached cluster settings: %w", err)
			}
			file = cached
			if !file.IsEmpty() {
				xlog.Warn("The cluster settings are empty; offering the last cluster settings this frontend applied", "keys", file.SetKeys())
			}
		}
	}
	seed := a.seedRuntime
	if seed == nil {
		seed = func(ctx context.Context, svc *clustersettings.Service, env, file config.RuntimeSettings) (bool, error) {
			return svc.SeedRuntime(ctx, env, file, "frontend start")
		}
	}
	seeded, err := seed(ctx, svc, a.withoutAddonOwnerSettings(a.startupClusterEnv), a.withoutAddonOwnerSettings(file))
	if err != nil {
		return fmt.Errorf("seeding the cluster runtime settings: %w", err)
	}
	if seeded {
		xlog.Info("Stored this frontend's runtime settings in the cluster settings")
	}
	return nil
}

// applyClusterRuntimeDocument puts the cluster runtime document into effect
// on this frontend. A cluster-wide setting the document does not hold takes
// the value of this frontend's env, flags or default, never the value of its
// runtime_settings.json. Only the settings that changed since the last
// document are applied, so their services restart only when they must. A
// security setting that this frontend's env or flags set to a stricter
// value keeps that value here: the environment of a frontend is a floor the
// cluster cannot lower.
func (a *Application) applyClusterRuntimeDocument(doc config.RuntimeSettings) {
	if !a.clusterRuntimeReady.Load() {
		// Not seeded yet: StartClusterSettings applies the document then.
		return
	}
	a.clusterRuntimeMu.Lock()
	defer a.clusterRuntimeMu.Unlock()
	effective := a.startupClusterValues
	effective.MergeNonNil(doc)
	effective = a.withoutAddonOwnerSettings(effective)
	if floor := config.StricterSettings(a.startupClusterEnv, effective); !floor.IsEmpty() {
		xlog.Warn("This frontend's environment is stricter than the cluster settings; the environment applies here", "keys", floor.SetKeys())
		effective.MergeNonNil(floor)
	}
	if err := a.ApplicationConfig().WriteClusterSettingsCache(doc); err != nil {
		xlog.Warn("could not cache the cluster settings", "error", err)
	}
	changed := config.ChangedSettings(a.clusterRuntimeApplied, effective)
	a.clusterRuntimeApplied = effective
	if changed.IsEmpty() {
		return
	}
	if _, err := a.applyLiveSettings(changed, a.CaptureLiveSettingsBaseline(), a.watchdogReady.Load()); err != nil {
		xlog.Error("applying the cluster settings", "error", err)
	}
}

// withoutAddonOwnerSettings drops the settings of the add-on owner
// (config.AddonOwnerSettingKeys) from s when add-ons are enabled: the
// owner's host settings store is their authority then, so they are neither
// stored in the cluster settings nor applied from them.
func (a *Application) withoutAddonOwnerSettings(s config.RuntimeSettings) config.RuntimeSettings {
	if !a.ApplicationConfig().Addons.Enabled {
		return s
	}
	_, rest := config.SplitAddonOwnerSettings(s)
	return rest
}

// updateAddonOwnerSettings changes settings of the add-on owner through its
// host settings store, which is open only on the owner. A frontend whose
// owner runs elsewhere refuses them, as POST /api/settings does.
func (a *Application) updateAddonOwnerSettings(ctx context.Context, patch config.RuntimeSettings) error {
	store := a.addonHostSettings
	if store == nil {
		return fmt.Errorf("%s: set on the add-on owner, not through the runtime settings of this frontend", strings.Join(patch.SetKeys(), ", "))
	}
	b, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	var hp hostsettings.Patch
	if err := json.Unmarshal(b, &hp); err != nil {
		return err
	}
	// Another writer can move the revision between the read and the write.
	for range 3 {
		var s hostsettings.Snapshot
		if s, err = store.Snapshot(ctx); err != nil {
			return err
		}
		_, err = store.Update(ctx, hp, s.Revision, uuid.NewString())
		if !errors.Is(err, hostsettings.ErrConflict) {
			return err
		}
	}
	return err
}

// UpdateClusterSettings stores the cluster-wide runtime settings of patch
// (config.ClusterSettingKeys) for every frontend, at revision expected when
// it is set. It returns the new revision. Only for distributed mode; in
// standalone mode the caller writes runtime_settings.json.
func (a *Application) UpdateClusterSettings(ctx context.Context, patch config.RuntimeSettings, expected *int64, by string) (int64, error) {
	cs := a.ClusterSettings()
	if cs == nil {
		return 0, ErrClusterSettingsUnavailable
	}
	_, rev, err := cs.UpdateRuntime(ctx, patch, expected, by)
	return rev, err
}

// UpdateRuntimeSettings stores and applies a settings patch from a place
// other than POST /api/settings (an assistant tool, an add-on host page):
// its cluster-wide settings go to the cluster document in distributed mode,
// the rest to this frontend's runtime_settings.json.
func (a *Application) UpdateRuntimeSettings(ctx context.Context, patch config.RuntimeSettings, by string) error {
	if a.ApplicationConfig().Addons.Enabled {
		owner, rest := config.SplitAddonOwnerSettings(patch)
		if !owner.IsEmpty() {
			if err := a.updateAddonOwnerSettings(ctx, owner); err != nil {
				return err
			}
		}
		patch = rest
		if patch.IsEmpty() {
			return nil
		}
	}
	if a.ClusterSettingsPending() {
		memory, rest := config.SplitMemorySettings(patch)
		if cluster, _ := config.SplitClusterSettings(rest); !memory.IsEmpty() || !cluster.IsEmpty() {
			return ErrClusterSettingsUnavailable
		}
	}
	if a.ClusterSettings() != nil {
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
