package application

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/xlog"
)

// LiveSettingsBaseline holds the values that the side effects of a settings
// change compare against. Take it before the settings file is written: the
// file watcher applies the new file on its own goroutine, so a later
// snapshot can already hold the new values and hide the change.
type LiveSettingsBaseline struct {
	galleries, backendGalleries []config.Gallery
	preferDevelopmentBackends   bool
	p2p                         config.P2PSettings
}

// CaptureLiveSettingsBaseline snapshots the values ApplyLiveSettings
// compares against.
func (a *Application) CaptureLiveSettingsBaseline() LiveSettingsBaseline {
	cfg := a.ApplicationConfig()
	return LiveSettingsBaseline{
		galleries:                 slices.Clone(cfg.Galleries),
		backendGalleries:          slices.Clone(cfg.BackendGalleries),
		preferDevelopmentBackends: cfg.PreferDevelopmentBackends,
		p2p:                       cfg.P2P,
	}
}

// LiveSettingsError is a settings change that reached the config but whose
// service did not follow it.
type LiveSettingsError struct {
	Service string
	Err     error
}

func (e *LiveSettingsError) Error() string { return fmt.Sprintf("%s: %v", e.Service, e.Err) }
func (e *LiveSettingsError) Unwrap() error { return e.Err }

// settingsHooks are the side effects that live outside this package (the
// Open Responses store). They run after every live apply.
type settingsHooks struct {
	mu    sync.Mutex
	hooks []func(config.RuntimeSettings)
}

// AddSettingsHook registers fn to run with every settings change put into
// effect on this frontend, from a save here or from the cluster document.
func (a *Application) AddSettingsHook(fn func(config.RuntimeSettings)) {
	a.settingsHooks.mu.Lock()
	defer a.settingsHooks.mu.Unlock()
	a.settingsHooks.hooks = append(a.settingsHooks.hooks, fn)
}

func (a *Application) runSettingsHooks(s config.RuntimeSettings) {
	a.settingsHooks.mu.Lock()
	hooks := slices.Clone(a.settingsHooks.hooks)
	a.settingsHooks.mu.Unlock()
	for _, fn := range hooks {
		fn(s)
	}
}

// ApplyLiveSettings puts settings into effect on this frontend: the config
// and the services that follow it (galleries, libraries, API keys, logging,
// eviction, watchdog, MITM listener, P2P host). It reports whether a restart
// is needed for a setting read only at start. POST /api/settings calls it
// after writing the file, and every frontend calls it with a new cluster
// document.
func (a *Application) ApplyLiveSettings(settings config.RuntimeSettings, base LiveSettingsBaseline) (restartRequired bool, err error) {
	return a.applyLiveSettings(settings, base, true)
}

// applyLiveSettings is ApplyLiveSettings; with services false it changes
// only the config, for a cluster document applied while the frontend starts
// (the services read the config when they start, later).
func (a *Application) applyLiveSettings(settings config.RuntimeSettings, base LiveSettingsBaseline, services bool) (bool, error) {
	cfg := a.ApplicationConfig()
	watchdogChanged := cfg.ApplyRuntimeSettings(&settings)
	restartRequired := base.preferDevelopmentBackends != cfg.PreferDevelopmentBackends
	if settings.ApiKeys != nil {
		cfg.SetAPIKeys(config.APIKeysFromRuntime, *settings.ApiKeys)
	}
	gallery.ResetGalleryModelCacheIfChanged(base.galleries, base.backendGalleries, cfg)
	if !services {
		return restartRequired, nil
	}

	if settings.OfficialLibraries != nil {
		// The shipped default sources of every kind follow the switch now.
		if err := a.ApplyLibraries(); err != nil {
			xlog.Warn("could not apply the official libraries setting", "error", err)
		}
	}
	if settings.VRAMPersistentCache != nil || settings.AutoloadGalleries != nil {
		if cfg.VRAMPersistentCache && cfg.AutoloadGalleries {
			vram.ConfigurePersistentCache(filepath.Join(cfg.SystemState.Model.ModelsPath, "..", "cache", "vram"), 24*time.Hour)
		} else {
			vram.DisablePersistentCache()
		}
	}
	if settings.EnableBackendLogging != nil {
		a.ModelLoader().SetBackendLoggingEnabled(*settings.EnableBackendLogging)
		xlog.Info("Updated backend logging setting", "enableBackendLogging", *settings.EnableBackendLogging)
	}
	if settings.BackendLogsPersist != nil || settings.BackendLogsMaxSizeMB != nil || settings.BackendLogsRetentionDays != nil {
		a.configureBackendLogs()
	}
	if settings.ForceEvictionWhenBusy != nil {
		if wd := a.ModelLoader().GetWatchDog(); wd != nil {
			wd.SetForceEvictionWhenBusy(*settings.ForceEvictionWhenBusy)
			xlog.Info("Updated watchdog force eviction when busy setting", "forceEvictionWhenBusy", *settings.ForceEvictionWhenBusy)
		}
	}
	if settings.VRAMRequirementEviction != nil {
		if wd := a.ModelLoader().GetWatchDog(); wd != nil {
			wd.SetVRAMRequirementEviction(*settings.VRAMRequirementEviction)
			xlog.Info("Updated watchdog VRAM requirement eviction setting", "vramRequirementEviction", *settings.VRAMRequirementEviction)
		}
	}
	if settings.LRUEvictionMaxRetries != nil || settings.LRUEvictionRetryInterval != nil {
		a.ModelLoader().SetLRUEvictionRetrySettings(cfg.LRUEvictionMaxRetries, cfg.LRUEvictionRetryInterval)
		xlog.Info("Updated LRU eviction retry settings", "maxRetries", cfg.LRUEvictionMaxRetries, "retryInterval", cfg.LRUEvictionRetryInterval)
	}
	if settings.ModelSwap != nil {
		a.ModelLoader().SetModelSwap(cfg.ModelSwapEnabled())
		xlog.Info("Updated model swap setting", "modelSwap", cfg.ModelSwapEnabled())
	}
	a.runSettingsHooks(settings)

	// The live start/stop decision derives from the post-apply config
	// (WatchdogShouldRun) rather than the raw watchdog_enabled field: the
	// React master toggle only ever writes the idle/busy flags, so keying
	// off watchdog_enabled left the live watchdog stopped on a cold enable
	// until the next restart (#9125).
	if watchdogChanged {
		if !cfg.WatchdogShouldRun() {
			if err := a.StopWatchdog(); err != nil {
				xlog.Error("Failed to stop watchdog", "error", err)
				return restartRequired, &LiveSettingsError{Service: "failed to stop watchdog", Err: err}
			}
		} else if err := a.RestartWatchdog(); err != nil {
			xlog.Error("Failed to restart watchdog", "error", err)
			return restartRequired, &LiveSettingsError{Service: "failed to restart watchdog", Err: err}
		}
	}

	// The per-host detector map is resolved once at listener start, so a
	// default-detector change is otherwise invisible to cloud-proxy traffic
	// until the next restart. RestartMITM is a no-op when the listener is
	// disabled.
	if settings.MITMListen != nil || settings.PIIDefaultDetectors != nil {
		if err := a.RestartMITM(); err != nil {
			xlog.Error("Failed to restart MITM proxy", "error", err)
			return restartRequired, &LiveSettingsError{Service: "failed to restart MITM proxy", Err: err}
		}
	}

	// A change of the P2P layer's settings restarts its host.
	if !p2pSettingsEqual(base.p2p, cfg.P2P) {
		// Another frontend running the identity is not a failure: this
		// one forwards to it.
		if err := a.RestartP2PNet(); err != nil && !errors.Is(err, errIdentityInUse) {
			return restartRequired, &LiveSettingsError{Service: "P2P did not start", Err: err}
		}
	}
	return restartRequired, nil
}

// p2pSettingsEqual compares the P2P settings before and after a change, so
// that a save of the whole settings page restarts the P2P host only when one
// of them changed.
func p2pSettingsEqual(a, b config.P2PSettings) bool {
	return a.EffectiveMode() == b.EffectiveMode() && a.DisablePublicDHT == b.DisablePublicDHT &&
		slices.Equal(a.BootstrapPeers, b.BootstrapPeers) && config.P2PRelaysEqual(a.Relays, b.Relays) &&
		a.NoRelayPaired == b.NoRelayPaired && a.EffectiveRelayMode() == b.EffectiveRelayMode() &&
		a.RelayRateLimit == b.RelayRateLimit && a.DisableMDNS == b.DisableMDNS
}
