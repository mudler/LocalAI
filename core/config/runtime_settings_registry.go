package config

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// fieldSpec is one runtime setting: how to snapshot it out of
// ApplicationConfig, how to apply it back, and how to decide at load time
// whether env/CLI already claimed the value. Every RuntimeSettings field is
// owned by exactly one spec (the registry completeness spec pins this), so
// GET /api/settings, POST /api/settings, boot, and the file watcher can
// never drift apart per-field again (the bug class behind #10845).
type fieldSpec struct {
	// jsonNames this spec owns; a single entry except for composite rows
	// (max_active_backends + its deprecated alias single_backend).
	jsonNames []string
	// requiresRestart is the legacy service-reconfiguration marker consumed
	// by the settings endpoint as a watchdog restart signal. Server-only
	// restart notifications must not use this marker.
	requiresRestart bool
	// fileAuthoritative: at startup/watch time the persisted value applies
	// unconditionally - either no env/CLI source exists (branding) or the
	// file is defined as the owner (enable_backend_logging,
	// tracing_max_body_bytes).
	fileAuthoritative bool
	// snapshotOnly: echoed by ToRuntimeSettings but never applied by the
	// loops (api_keys: the endpoint and file watcher own the env merge).
	snapshotOnly bool
	snapshot     func(o *ApplicationConfig, s *RuntimeSettings)
	isSet        func(s *RuntimeSettings) bool
	// apply writes the (non-nil) settings value into o and reports whether
	// it was accepted (validation may reject it, e.g. a bad duration).
	apply func(o *ApplicationConfig, s *RuntimeSettings) bool
	// envSet reports whether env/CLI already set this field: the live value
	// differs from the option-less-run baseline (DefaultRuntimeBaseline).
	envSet func(current, baseline *ApplicationConfig) bool
}

type fieldOpt func(*fieldSpec)

// withApply replaces the apply step of a spec, for a setting whose value is
// checked before it is taken.
func withApply(f fieldSpec, apply func(o *ApplicationConfig, s *RuntimeSettings) bool) fieldSpec {
	f.apply = apply
	return f
}

// withEnvSet replaces the test that says whether env or a flag set the field.
func withEnvSet(f fieldSpec, envSet func(cur, base *ApplicationConfig) bool) fieldSpec {
	f.envSet = envSet
	return f
}

func restartRequired() fieldOpt { return func(f *fieldSpec) { f.requiresRestart = true } }
func fromFileAlways() fieldOpt  { return func(f *fieldSpec) { f.fileAuthoritative = true } }

func field[T comparable](name string, sel func(*RuntimeSettings) **T, get func(*ApplicationConfig) T, set func(*ApplicationConfig, T), opts ...fieldOpt) fieldSpec {
	return fieldEq(name, sel, get, set, func(a, b T) bool { return a == b }, opts...)
}

func fieldEq[T any](name string, sel func(*RuntimeSettings) **T, get func(*ApplicationConfig) T, set func(*ApplicationConfig, T), eq func(a, b T) bool, opts ...fieldOpt) fieldSpec {
	f := fieldSpec{
		jsonNames: []string{name},
		snapshot:  func(o *ApplicationConfig, s *RuntimeSettings) { v := get(o); *sel(s) = &v },
		isSet:     func(s *RuntimeSettings) bool { return *sel(s) != nil },
		apply:     func(o *ApplicationConfig, s *RuntimeSettings) bool { set(o, **sel(s)); return true },
		envSet:    func(cur, base *ApplicationConfig) bool { return !eq(get(cur), get(base)) },
	}
	for _, opt := range opts {
		opt(&f)
	}
	return f
}

// durationField maps a time.Duration config member to a duration-string
// settings field. fallback is the presentation default ToRuntimeSettings
// reports while the member is unset (0). envSet compares the raw durations
// rather than the formatted strings so the fallback text cannot mask an
// env-set value that happens to equal it.
func durationField(name string, sel func(*RuntimeSettings) **string, dur func(*ApplicationConfig) *time.Duration, fallback string, opts ...fieldOpt) fieldSpec {
	f := fieldSpec{
		jsonNames: []string{name},
		snapshot: func(o *ApplicationConfig, s *RuntimeSettings) {
			v := fallback
			if d := *dur(o); d > 0 {
				v = d.String()
			}
			*sel(s) = &v
		},
		isSet: func(s *RuntimeSettings) bool { return *sel(s) != nil },
		apply: func(o *ApplicationConfig, s *RuntimeSettings) bool {
			d, err := time.ParseDuration(**sel(s))
			if err != nil {
				xlog.Warn("invalid duration in runtime settings", "field", name, "value", **sel(s), "error", err)
				return false
			}
			*dur(o) = d
			return true
		},
		envSet: func(cur, base *ApplicationConfig) bool { return *dur(cur) != *dur(base) },
	}
	for _, opt := range opts {
		opt(&f)
	}
	return f
}

// loopIntField is a loop limit from 1 to hi; a value outside is refused.
func loopIntField(name string, hi int, sel func(*RuntimeSettings) **int, get func(*ApplicationConfig) int, set func(*ApplicationConfig, int)) fieldSpec {
	return withApply(field(name, sel, get, set), func(o *ApplicationConfig, s *RuntimeSettings) bool {
		v := **sel(s)
		if v < 1 || v > hi {
			xlog.Warn("invalid "+name+" in runtime settings", "value", v)
			return false
		}
		set(o, v)
		return true
	})
}

// nonNegativeIntField is an int setting that refuses a value under 0.
func nonNegativeIntField(name string, sel func(*RuntimeSettings) **int, get func(*ApplicationConfig) int, set func(*ApplicationConfig, int)) fieldSpec {
	return withApply(field(name, sel, get, set), func(o *ApplicationConfig, s *RuntimeSettings) bool {
		v := **sel(s)
		if v < 0 {
			xlog.Warn("invalid "+name+" in runtime settings", "value", v)
			return false
		}
		set(o, v)
		return true
	})
}

// runtimeSettingsFields is THE per-field description of every runtime
// setting. ToRuntimeSettings, ApplyRuntimeSettings, and
// ApplyRuntimeSettingsAtStartup are loops over this table; adding a setting
// means adding a RuntimeSettings struct field plus one row here (the
// registry completeness spec fails until both exist).
var runtimeSettingsFields = []fieldSpec{
	// Watchdog. The live master flag is post-processed by the apply loops
	// (WatchDog follows idle||busy; see ApplyRuntimeSettings).
	field("watchdog_enabled",
		func(s *RuntimeSettings) **bool { return &s.WatchdogEnabled },
		func(o *ApplicationConfig) bool { return o.WatchDog },
		func(o *ApplicationConfig, v bool) { o.WatchDog = v },
		restartRequired()),
	field("watchdog_idle_enabled",
		func(s *RuntimeSettings) **bool { return &s.WatchdogIdleEnabled },
		func(o *ApplicationConfig) bool { return o.WatchDogIdle },
		func(o *ApplicationConfig, v bool) { o.WatchDogIdle = v },
		restartRequired()),
	field("watchdog_busy_enabled",
		func(s *RuntimeSettings) **bool { return &s.WatchdogBusyEnabled },
		func(o *ApplicationConfig) bool { return o.WatchDogBusy },
		func(o *ApplicationConfig, v bool) { o.WatchDogBusy = v },
		restartRequired()),
	durationField("watchdog_idle_timeout",
		func(s *RuntimeSettings) **string { return &s.WatchdogIdleTimeout },
		func(o *ApplicationConfig) *time.Duration { return &o.WatchDogIdleTimeout },
		"15m", restartRequired()),
	durationField("watchdog_busy_timeout",
		func(s *RuntimeSettings) **string { return &s.WatchdogBusyTimeout },
		func(o *ApplicationConfig) *time.Duration { return &o.WatchDogBusyTimeout },
		"5m", restartRequired()),
	durationField("watchdog_interval",
		func(s *RuntimeSettings) **string { return &s.WatchdogInterval },
		func(o *ApplicationConfig) *time.Duration { return &o.WatchDogInterval },
		model.DefaultWatchdogInterval.String(), restartRequired()),

	// Backend management. max_active_backends and its deprecated alias
	// single_backend are one composite row: they must stay mutually
	// consistent and max_active_backends wins when both are posted.
	{
		jsonNames:       []string{"max_active_backends", "single_backend"},
		requiresRestart: true,
		snapshot: func(o *ApplicationConfig, s *RuntimeSettings) {
			mab := o.MaxActiveBackends
			sb := o.SingleBackend
			s.MaxActiveBackends = &mab
			s.SingleBackend = &sb
		},
		isSet: func(s *RuntimeSettings) bool { return s.MaxActiveBackends != nil || s.SingleBackend != nil },
		apply: func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if s.MaxActiveBackends != nil {
				o.MaxActiveBackends = *s.MaxActiveBackends
				o.SingleBackend = *s.MaxActiveBackends == 1
				return true
			}
			o.SingleBackend = *s.SingleBackend
			if *s.SingleBackend {
				o.MaxActiveBackends = 1
			} else {
				o.MaxActiveBackends = 0
			}
			return true
		},
		envSet: func(cur, base *ApplicationConfig) bool {
			return cur.MaxActiveBackends != base.MaxActiveBackends || cur.SingleBackend != base.SingleBackend
		},
	},
	field("official_libraries",
		func(s *RuntimeSettings) **bool { return &s.OfficialLibraries },
		func(o *ApplicationConfig) bool { return o.OfficialLibraries },
		func(o *ApplicationConfig, v bool) { o.OfficialLibraries = v }),
	field("auto_upgrade_backends",
		func(s *RuntimeSettings) **bool { return &s.AutoUpgradeBackends },
		func(o *ApplicationConfig) bool { return o.AutoUpgradeBackends },
		func(o *ApplicationConfig, v bool) { o.AutoUpgradeBackends = v }),
	field("keep_previous_versions",
		func(s *RuntimeSettings) **bool { return &s.KeepPreviousVersions },
		func(o *ApplicationConfig) bool { return o.KeepPreviousVersions },
		func(o *ApplicationConfig, v bool) { o.KeepPreviousVersions = v }),
	field("auto_upgrade_addons",
		func(s *RuntimeSettings) **bool { return &s.AutoUpgradeAddons },
		func(o *ApplicationConfig) bool { return o.AutoUpgradeAddons },
		func(o *ApplicationConfig, v bool) { o.AutoUpgradeAddons = v }),
	field("prefer_development_backends",
		func(s *RuntimeSettings) **bool { return &s.PreferDevelopmentBackends },
		func(o *ApplicationConfig) bool { return o.PreferDevelopmentBackends },
		func(o *ApplicationConfig, v bool) { o.PreferDevelopmentBackends = v }),

	// Memory reclaimer. Enabling it forces the watchdog master flag - that
	// cross-field invariant lives in the apply loops, not here.
	field("memory_reclaimer_enabled",
		func(s *RuntimeSettings) **bool { return &s.MemoryReclaimerEnabled },
		func(o *ApplicationConfig) bool { return o.MemoryReclaimerEnabled },
		func(o *ApplicationConfig, v bool) { o.MemoryReclaimerEnabled = v },
		restartRequired()),
	{
		jsonNames:       []string{"memory_reclaimer_threshold"},
		requiresRestart: true,
		snapshot: func(o *ApplicationConfig, s *RuntimeSettings) {
			v := o.MemoryReclaimerThreshold
			s.MemoryReclaimerThreshold = &v
		},
		isSet: func(s *RuntimeSettings) bool { return s.MemoryReclaimerThreshold != nil },
		apply: func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := *s.MemoryReclaimerThreshold
			if v <= 0 || v > 1.0 {
				xlog.Warn("memory_reclaimer_threshold out of range (0,1], ignoring", "value", v)
				return false
			}
			o.MemoryReclaimerThreshold = v
			return true
		},
		envSet: func(cur, base *ApplicationConfig) bool {
			return cur.MemoryReclaimerThreshold != base.MemoryReclaimerThreshold
		},
	},

	// Eviction.
	field("force_eviction_when_busy",
		func(s *RuntimeSettings) **bool { return &s.ForceEvictionWhenBusy },
		func(o *ApplicationConfig) bool { return o.ForceEvictionWhenBusy },
		func(o *ApplicationConfig, v bool) { o.ForceEvictionWhenBusy = v }),
	field("size_aware_eviction",
		func(s *RuntimeSettings) **bool { return &s.SizeAwareEviction },
		func(o *ApplicationConfig) bool { return o.SizeAwareEviction },
		func(o *ApplicationConfig, v bool) { o.SizeAwareEviction = v }),
	field("vram_requirement_eviction",
		func(s *RuntimeSettings) **bool { return &s.VRAMRequirementEviction },
		func(o *ApplicationConfig) bool { return o.VRAMRequirementEviction },
		func(o *ApplicationConfig, v bool) { o.VRAMRequirementEviction = v },
		restartRequired()),
	field("lru_eviction_max_retries",
		func(s *RuntimeSettings) **int { return &s.LRUEvictionMaxRetries },
		func(o *ApplicationConfig) int { return o.LRUEvictionMaxRetries },
		func(o *ApplicationConfig, v int) { o.LRUEvictionMaxRetries = v }),
	durationField("lru_eviction_retry_interval",
		func(s *RuntimeSettings) **string { return &s.LRUEvictionRetryInterval },
		func(o *ApplicationConfig) *time.Duration { return &o.LRUEvictionRetryInterval },
		"1s"),
	field("model_swap",
		func(s *RuntimeSettings) **bool { return &s.ModelSwap },
		func(o *ApplicationConfig) bool { return !o.DisableModelSwap },
		func(o *ApplicationConfig, v bool) { o.DisableModelSwap = !v }),
	field("distributed_memory_eviction",
		func(s *RuntimeSettings) **bool { return &s.DistributedMemoryEviction },
		func(o *ApplicationConfig) bool { return o.DistributedMemoryEviction },
		func(o *ApplicationConfig, v bool) { o.DistributedMemoryEviction = v }),

	// Performance.
	field("threads",
		func(s *RuntimeSettings) **int { return &s.Threads },
		func(o *ApplicationConfig) int { return o.Threads },
		func(o *ApplicationConfig, v int) {
			// A saved value that differs from the detected default is the
			// operator's choice, which workers must keep.
			if v != o.Threads {
				o.ThreadsAutoDetected = false
			}
			o.Threads = v
		}),
	field("context_size",
		func(s *RuntimeSettings) **int { return &s.ContextSize },
		func(o *ApplicationConfig) int { return o.ContextSize },
		func(o *ApplicationConfig, v int) { o.ContextSize = v }),
	field("artifact_download_concurrency",
		func(s *RuntimeSettings) **int { return &s.ArtifactDownloadConcurrency },
		func(o *ApplicationConfig) int { return o.ArtifactDownloadConcurrency },
		func(o *ApplicationConfig, v int) {
			if v < 1 {
				v = 1
			}
			o.ArtifactDownloadConcurrency = v
		}),
	field("max_concurrent_backend_operations",
		func(s *RuntimeSettings) **int { return &s.MaxConcurrentBackendOperations },
		func(o *ApplicationConfig) int { return o.MaxConcurrentBackendOperations },
		func(o *ApplicationConfig, v int) {
			o.SetMaxConcurrentBackendOperations(v)
		}),
	field("max_concurrent_model_operations",
		func(s *RuntimeSettings) **int { return &s.MaxConcurrentModelOperations },
		func(o *ApplicationConfig) int { return o.MaxConcurrentModelOperations },
		func(o *ApplicationConfig, v int) {
			o.SetMaxConcurrentModelOperations(v)
		}),
	// VRAM budget: the cap string ("80%"/"12GB"/"" = uncapped). The live
	// side effect (xsysinfo.SetDefaultVRAMBudget) is post-processing in the
	// apply loop, not here - the row only owns the config member, matching
	// how the memory-reclaimer/watchdog cross-field effects are handled.
	field("vram_budget",
		func(s *RuntimeSettings) **string { return &s.VRAMBudget },
		func(o *ApplicationConfig) string { return o.VRAMBudget },
		func(o *ApplicationConfig, v string) { o.VRAMBudget = v }),
	field("f16",
		func(s *RuntimeSettings) **bool { return &s.F16 },
		func(o *ApplicationConfig) bool { return o.F16 },
		func(o *ApplicationConfig, v bool) { o.F16 = v }),
	field("debug",
		func(s *RuntimeSettings) **bool { return &s.Debug },
		func(o *ApplicationConfig) bool { return o.Debug },
		func(o *ApplicationConfig, v bool) { o.Debug = v }),
	field("enable_tracing",
		func(s *RuntimeSettings) **bool { return &s.EnableTracing },
		func(o *ApplicationConfig) bool { return o.EnableTracing },
		func(o *ApplicationConfig, v bool) { o.EnableTracing = v }),
	field("tracing_max_items",
		func(s *RuntimeSettings) **int { return &s.TracingMaxItems },
		func(o *ApplicationConfig) int { return o.TracingMaxItems },
		func(o *ApplicationConfig, v int) { o.TracingMaxItems = v }),
	// The on-disk setting overrides the CLI/env default by design: 0 in the
	// file means "uncapped" and must not be mistaken for "unset".
	field("tracing_max_body_bytes",
		func(s *RuntimeSettings) **int { return &s.TracingMaxBodyBytes },
		func(o *ApplicationConfig) int { return o.TracingMaxBodyBytes },
		func(o *ApplicationConfig, v int) { o.TracingMaxBodyBytes = v },
		fromFileAlways()),
	// Backend logging defaults on in single mode; a persisted false is the
	// UI toggle-off and must win over that default on restart. No env/CLI
	// source exists, so the file is authoritative.
	field("enable_backend_logging",
		func(s *RuntimeSettings) **bool { return &s.EnableBackendLogging },
		func(o *ApplicationConfig) bool { return o.EnableBackendLogging },
		func(o *ApplicationConfig, v bool) { o.EnableBackendLogging = v },
		fromFileAlways()),
	field("backend_logs_persist",
		func(s *RuntimeSettings) **bool { return &s.BackendLogsPersist },
		func(o *ApplicationConfig) bool { return !o.BackendLogs.PersistDisabled },
		func(o *ApplicationConfig, v bool) { o.BackendLogs.PersistDisabled = !v }),
	withApply(field("backend_logs_max_size_mb",
		func(s *RuntimeSettings) **int { return &s.BackendLogsMaxSizeMB },
		func(o *ApplicationConfig) int { return cmp.Or(o.BackendLogs.MaxSizeMB, model.DefaultLogMaxSizeMB) },
		func(o *ApplicationConfig, v int) { o.BackendLogs.MaxSizeMB = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.BackendLogsMaxSizeMB; v < 1 || v > MaxBackendLogsSizeMB {
				xlog.Warn("invalid backend_logs_max_size_mb in runtime settings", "value", v)
				return false
			}
			o.BackendLogs.MaxSizeMB = *s.BackendLogsMaxSizeMB
			return true
		}),
	withApply(field("backend_logs_retention_days",
		func(s *RuntimeSettings) **int { return &s.BackendLogsRetentionDays },
		func(o *ApplicationConfig) int {
			return cmp.Or(o.BackendLogs.RetentionDays, model.DefaultLogRetentionDays)
		},
		func(o *ApplicationConfig, v int) { o.BackendLogs.RetentionDays = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.BackendLogsRetentionDays; v < 1 || v > MaxBackendLogsRetentionDays {
				xlog.Warn("invalid backend_logs_retention_days in runtime settings", "value", v)
				return false
			}
			o.BackendLogs.RetentionDays = *s.BackendLogsRetentionDays
			return true
		}),

	// Security / CORS. The "csrf" wire field carries DisableCSRF (historic
	// naming kept for API compatibility).
	field("cors",
		func(s *RuntimeSettings) **bool { return &s.CORS },
		func(o *ApplicationConfig) bool { return o.CORS },
		func(o *ApplicationConfig, v bool) { o.CORS = v }),
	field("csrf",
		func(s *RuntimeSettings) **bool { return &s.CSRF },
		func(o *ApplicationConfig) bool { return o.DisableCSRF },
		func(o *ApplicationConfig, v bool) { o.DisableCSRF = v }),
	field("cors_allow_origins",
		func(s *RuntimeSettings) **string { return &s.CORSAllowOrigins },
		func(o *ApplicationConfig) string { return o.CORSAllowOrigins },
		func(o *ApplicationConfig, v string) { o.CORSAllowOrigins = v }),

	// The P2P layer. Values are checked by the settings endpoint before they
	// are stored; a bad value in the file is refused here.
	withApply(field("p2p_mode",
		func(s *RuntimeSettings) **string { return &s.P2PMode },
		func(o *ApplicationConfig) string { return string(o.P2P.EffectiveMode()) },
		func(o *ApplicationConfig, v string) { o.P2P.Mode = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if err := ValidateP2PMode(*s.P2PMode); err != nil {
				xlog.Warn("invalid p2p_mode in runtime settings", "error", err)
				return false
			}
			o.P2P.Mode = strings.ToLower(strings.TrimSpace(*s.P2PMode))
			return true
		}),
	field("p2p_public_dht",
		func(s *RuntimeSettings) **bool { return &s.P2PPublicDHT },
		func(o *ApplicationConfig) bool { return !o.P2P.DisablePublicDHT },
		func(o *ApplicationConfig, v bool) { o.P2P.DisablePublicDHT = !v }),
	withApply(fieldEq("p2p_bootstrap_peers",
		func(s *RuntimeSettings) **[]string { return &s.P2PBootstrapPeers },
		func(o *ApplicationConfig) []string { return slices.Clone(o.P2P.BootstrapPeers) },
		func(o *ApplicationConfig, v []string) { o.P2P.BootstrapPeers = slices.Clone(v) },
		slices.Equal[[]string]),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if err := ValidateP2PPeerAddrs(*s.P2PBootstrapPeers); err != nil {
				xlog.Warn("invalid p2p_bootstrap_peers in runtime settings", "error", err)
				return false
			}
			o.P2P.BootstrapPeers = slices.Clone(*s.P2PBootstrapPeers)
			return true
		}),
	withApply(fieldEq("p2p_relays",
		func(s *RuntimeSettings) **[]P2PRelay { return &s.P2PRelays },
		func(o *ApplicationConfig) []P2PRelay { return slices.Clone(o.P2P.Relays) },
		func(o *ApplicationConfig, v []P2PRelay) { o.P2P.Relays = slices.Clone(v) },
		P2PRelaysEqual),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if err := ValidateP2PRelays(*s.P2PRelays); err != nil {
				xlog.Warn("invalid p2p_relays in runtime settings", "error", err)
				return false
			}
			o.P2P.Relays = slices.Clone(*s.P2PRelays)
			return true
		}),
	field("p2p_relay_paired",
		func(s *RuntimeSettings) **bool { return &s.P2PRelayPaired },
		func(o *ApplicationConfig) bool { return !o.P2P.NoRelayPaired },
		func(o *ApplicationConfig, v bool) { o.P2P.NoRelayPaired = !v }),
	withApply(field("p2p_relay_mode",
		func(s *RuntimeSettings) **string { return &s.P2PRelayMode },
		func(o *ApplicationConfig) string { return string(o.P2P.EffectiveRelayMode()) },
		func(o *ApplicationConfig, v string) { o.P2P.RelayMode = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if err := ValidateP2PRelayMode(*s.P2PRelayMode); err != nil {
				xlog.Warn("invalid p2p_relay_mode in runtime settings", "error", err)
				return false
			}
			o.P2P.RelayMode = strings.ToLower(strings.TrimSpace(*s.P2PRelayMode))
			return true
		}),
	withApply(field("p2p_relay_rate_limit",
		func(s *RuntimeSettings) **int64 { return &s.P2PRelayRateLimit },
		func(o *ApplicationConfig) int64 { return o.P2P.RelayRateLimit },
		func(o *ApplicationConfig, v int64) { o.P2P.RelayRateLimit = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if *s.P2PRelayRateLimit < 0 {
				xlog.Warn("invalid p2p_relay_rate_limit in runtime settings", "value", *s.P2PRelayRateLimit)
				return false
			}
			o.P2P.RelayRateLimit = *s.P2PRelayRateLimit
			return true
		}),
	field("p2p_mdns",
		func(s *RuntimeSettings) **bool { return &s.P2PMDNS },
		func(o *ApplicationConfig) bool { return !o.P2P.DisableMDNS },
		func(o *ApplicationConfig, v bool) { o.P2P.DisableMDNS = !v }),

	// Galleries. Gallery holds a Mirrors slice, so it is not comparable with
	// == and slices.Equal does not apply; GalleriesEqual walks the list
	// element-wise against the baseline's default gallery list, mirrors
	// included, so a list that differs only by its mirrors still counts as
	// env/CLI-set.
	fieldEq("galleries",
		func(s *RuntimeSettings) **[]Gallery { return &s.Galleries },
		func(o *ApplicationConfig) []Gallery { return o.Galleries },
		func(o *ApplicationConfig, v []Gallery) { o.Galleries = v },
		GalleriesEqual),
	fieldEq("backend_galleries",
		func(s *RuntimeSettings) **[]Gallery { return &s.BackendGalleries },
		func(o *ApplicationConfig) []Gallery { return o.BackendGalleries },
		func(o *ApplicationConfig, v []Gallery) { o.BackendGalleries = v },
		GalleriesEqual),
	field("autoload_galleries",
		func(s *RuntimeSettings) **bool { return &s.AutoloadGalleries },
		func(o *ApplicationConfig) bool { return o.AutoloadGalleries },
		func(o *ApplicationConfig, v bool) { o.AutoloadGalleries = v }),
	field("autoload_backend_galleries",
		func(s *RuntimeSettings) **bool { return &s.AutoloadBackendGalleries },
		func(o *ApplicationConfig) bool { return o.AutoloadBackendGalleries },
		func(o *ApplicationConfig, v bool) { o.AutoloadBackendGalleries = v }),
	field("vram_persistent_cache",
		func(s *RuntimeSettings) **bool { return &s.VRAMPersistentCache },
		func(o *ApplicationConfig) bool { return o.VRAMPersistentCache },
		func(o *ApplicationConfig, v bool) { o.VRAMPersistentCache = v }),
	// Disk tier of the llama.cpp prompt cache. No restart: the janitor reads
	// the values at each sweep, a backend gets them at its next start, and
	// the namespace is decided per request.
	field("prompt_cache_disk",
		func(s *RuntimeSettings) **bool { return &s.PromptCacheDisk },
		func(o *ApplicationConfig) bool { return !o.PromptCache.DiskDisabled },
		func(o *ApplicationConfig, v bool) { o.PromptCache.DiskDisabled = !v }),
	field("prompt_cache_cluster",
		func(s *RuntimeSettings) **bool { return &s.PromptCacheCluster },
		func(o *ApplicationConfig) bool { return o.PromptCache.Cluster },
		func(o *ApplicationConfig, v bool) { o.PromptCache.Cluster = v }),
	nonNegativeIntField("prompt_cache_cluster_max_size_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheClusterMaxSizeMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.ClusterMaxSizeMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.ClusterMaxSizeMiB = v }),
	nonNegativeIntField("prompt_cache_cluster_user_quota_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheClusterUserQuotaMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.ClusterUserQuotaMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.ClusterUserQuotaMiB = v }),
	nonNegativeIntField("prompt_cache_cluster_upload_mbps",
		func(s *RuntimeSettings) **int { return &s.PromptCacheClusterUploadMbps },
		func(o *ApplicationConfig) int { return o.PromptCache.ClusterUploadMbps },
		func(o *ApplicationConfig, v int) { o.PromptCache.ClusterUploadMbps = v }),
	field("prompt_cache_disk_reclaim",
		func(s *RuntimeSettings) **bool { return &s.PromptCacheDiskReclaim },
		func(o *ApplicationConfig) bool { return !o.PromptCache.ReclaimDisabled },
		func(o *ApplicationConfig, v bool) { o.PromptCache.ReclaimDisabled = !v }),
	field("prompt_cache_disk_reclaim_dry_run",
		func(s *RuntimeSettings) **bool { return &s.PromptCacheDiskReclaimDryRun },
		func(o *ApplicationConfig) bool { return o.PromptCache.ReclaimDryRun },
		func(o *ApplicationConfig, v bool) { o.PromptCache.ReclaimDryRun = v }),
	withApply(field("prompt_cache_disk_max_size_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheDiskMaxSizeMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.MaxSizeMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.MaxSizeMiB = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PromptCacheDiskMaxSizeMiB; v >= 0 {
				o.PromptCache.MaxSizeMiB = v
				return true
			}
			xlog.Warn("invalid prompt_cache_disk_max_size_mib in runtime settings", "value", *s.PromptCacheDiskMaxSizeMiB)
			return false
		}),
	withApply(durationField("prompt_cache_disk_ttl",
		func(s *RuntimeSettings) **string { return &s.PromptCacheDiskTTL },
		func(o *ApplicationConfig) *time.Duration { return &o.PromptCache.TTL },
		DefaultPromptCacheTTL.String()),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			d, err := time.ParseDuration(*s.PromptCacheDiskTTL)
			if err != nil || d <= 0 {
				xlog.Warn("invalid prompt_cache_disk_ttl in runtime settings", "value", *s.PromptCacheDiskTTL)
				return false
			}
			o.PromptCache.TTL = d
			return true
		}),
	field("prompt_cache_disk_user_quota_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheDiskUserQuotaMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.UserQuotaMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.UserQuotaMiB = v }),
	withApply(field("prompt_cache_disk_min_tokens",
		func(s *RuntimeSettings) **int { return &s.PromptCacheDiskMinTokens },
		func(o *ApplicationConfig) int { return o.PromptCache.MinTokens },
		func(o *ApplicationConfig, v int) { o.PromptCache.MinTokens = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PromptCacheDiskMinTokens; v > 0 {
				o.PromptCache.MinTokens = v
				return true
			}
			xlog.Warn("invalid prompt_cache_disk_min_tokens in runtime settings", "value", *s.PromptCacheDiskMinTokens)
			return false
		}),
	field("prompt_cache_disk_shared",
		func(s *RuntimeSettings) **bool { return &s.PromptCacheDiskShared },
		func(o *ApplicationConfig) bool { return o.PromptCache.Shared },
		func(o *ApplicationConfig, v bool) { o.PromptCache.Shared = v }),
	withApply(field("prompt_cache_disk_low_free_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheDiskLowFreeMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.LowFreeMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.LowFreeMiB = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PromptCacheDiskLowFreeMiB; v >= 0 {
				o.PromptCache.LowFreeMiB = v
				return true
			}
			xlog.Warn("invalid prompt_cache_disk_low_free_mib in runtime settings", "value", *s.PromptCacheDiskLowFreeMiB)
			return false
		}),
	withApply(field("prompt_cache_disk_critical_free_mib",
		func(s *RuntimeSettings) **int { return &s.PromptCacheDiskCriticalFreeMiB },
		func(o *ApplicationConfig) int { return o.PromptCache.CriticalFreeMiB },
		func(o *ApplicationConfig, v int) { o.PromptCache.CriticalFreeMiB = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PromptCacheDiskCriticalFreeMiB; v >= 0 {
				o.PromptCache.CriticalFreeMiB = v
				return true
			}
			xlog.Warn("invalid prompt_cache_disk_critical_free_mib in runtime settings", "value", *s.PromptCacheDiskCriticalFreeMiB)
			return false
		}),

	// API keys: echoed for the UI, but the apply loops never touch them.
	// The settings endpoint and the file watcher own the env+runtime merge
	// (MergeAPIKeys) because env keys must always survive.
	{
		jsonNames:    []string{"api_keys"},
		snapshotOnly: true,
		snapshot: func(o *ApplicationConfig, s *RuntimeSettings) {
			keys := o.ApiKeys
			s.ApiKeys = &keys
		},
		isSet: func(s *RuntimeSettings) bool { return s.ApiKeys != nil },
	},

	// Open Responses TTL: "0" or "" mean "no expiration" on the wire.
	{
		jsonNames: []string{"open_responses_store_ttl"},
		snapshot: func(o *ApplicationConfig, s *RuntimeSettings) {
			v := "0"
			if o.OpenResponsesStoreTTL > 0 {
				v = o.OpenResponsesStoreTTL.String()
			}
			s.OpenResponsesStoreTTL = &v
		},
		isSet: func(s *RuntimeSettings) bool { return s.OpenResponsesStoreTTL != nil },
		apply: func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := *s.OpenResponsesStoreTTL
			if v == "0" || v == "" {
				o.OpenResponsesStoreTTL = 0
				return true
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				xlog.Warn("invalid open_responses_store_ttl in runtime settings", "value", v, "error", err)
				return false
			}
			o.OpenResponsesStoreTTL = d
			return true
		},
		envSet: func(cur, base *ApplicationConfig) bool {
			return cur.OpenResponsesStoreTTL != base.OpenResponsesStoreTTL
		},
	},

	// Agent Pool.
	field("collections_enabled",
		func(s *RuntimeSettings) **bool { return &s.CollectionsEnabled },
		func(o *ApplicationConfig) bool { return o.Collections.Enabled },
		func(o *ApplicationConfig, v bool) { o.Collections.Enabled = v },
		restartRequired()),
	field("collections_default_model",
		func(s *RuntimeSettings) **string { return &s.CollectionsDefaultModel },
		func(o *ApplicationConfig) string { return o.Collections.DefaultModel },
		func(o *ApplicationConfig, v string) { o.Collections.DefaultModel = v },
		restartRequired()),
	field("chats_vision_model",
		func(s *RuntimeSettings) **string { return &s.ChatsVisionModel },
		func(o *ApplicationConfig) string { return o.ChatsVisionModel },
		func(o *ApplicationConfig, v string) { o.ChatsVisionModel = v }),
	field("chats_transcription_model",
		func(s *RuntimeSettings) **string { return &s.ChatsTranscriptionModel },
		func(o *ApplicationConfig) string { return o.ChatsTranscriptionModel },
		func(o *ApplicationConfig, v string) { o.ChatsTranscriptionModel = v }),
	field("collections_embedding_model",
		func(s *RuntimeSettings) **string { return &s.CollectionsEmbeddingModel },
		func(o *ApplicationConfig) string { return o.Collections.EmbeddingModel },
		func(o *ApplicationConfig, v string) { o.Collections.EmbeddingModel = v },
		restartRequired()),
	field("collections_reranker_model",
		func(s *RuntimeSettings) **string { return &s.CollectionsRerankerModel },
		func(o *ApplicationConfig) string { return o.Collections.RerankerModel },
		func(o *ApplicationConfig, v string) { o.Collections.RerankerModel = v },
		restartRequired()),
	field("collections_max_chunking_size",
		func(s *RuntimeSettings) **int { return &s.CollectionsMaxChunkingSize },
		func(o *ApplicationConfig) int { return o.Collections.MaxChunkingSize },
		func(o *ApplicationConfig, v int) { o.Collections.MaxChunkingSize = v },
		restartRequired()),
	field("collections_chunk_overlap",
		func(s *RuntimeSettings) **int { return &s.CollectionsChunkOverlap },
		func(o *ApplicationConfig) int { return o.Collections.ChunkOverlap },
		func(o *ApplicationConfig, v int) { o.Collections.ChunkOverlap = v },
		restartRequired()),
	field("collections_db_path",
		func(s *RuntimeSettings) **string { return &s.CollectionsDBPath },
		func(o *ApplicationConfig) string { return o.Collections.CollectionDBPath },
		func(o *ApplicationConfig, v string) { o.Collections.CollectionDBPath = v },
		restartRequired()),
	field("collections_vector_engine",
		func(s *RuntimeSettings) **string { return &s.CollectionsVectorEngine },
		func(o *ApplicationConfig) string { return o.Collections.VectorEngine },
		func(o *ApplicationConfig, v string) { o.Collections.VectorEngine = v },
		restartRequired()),
	field("collections_database_url",
		func(s *RuntimeSettings) **string { return &s.CollectionsDatabaseURL },
		func(o *ApplicationConfig) string { return o.Collections.DatabaseURL },
		func(o *ApplicationConfig, v string) { o.Collections.DatabaseURL = v },
		restartRequired()),

	// Distributed disk-headroom admission check: stored as the negation for UI
	// clarity (the config member is the "disabled" flag so its zero value is
	// the safe, enabled default). No restartRequired(): the SmartRouter reads
	// the ApplicationConfig member live on every scheduling decision, which is
	// the whole point of exposing it here rather than as env/CLI only.
	field("distributed_disk_headroom_check",
		func(s *RuntimeSettings) **bool { return &s.DistributedDiskHeadroomCheck },
		func(o *ApplicationConfig) bool { return !o.Distributed.DiskHeadroomDisabled },
		func(o *ApplicationConfig, v bool) { o.Distributed.DiskHeadroomDisabled = !v }),

	// Inference placement. Read per load by the fused router: no restart.
	// The value shown is the effective one, which depends on --distributed.
	// Only a value that was chosen counts as set by env or flag: otherwise
	// every distributed frontend would differ from the baseline and write
	// its default into the cluster settings.
	withApply(withEnvSet(field("local_inference",
		func(s *RuntimeSettings) **string { return &s.LocalInference },
		func(o *ApplicationConfig) string { return o.EffectiveLocalInference() },
		func(o *ApplicationConfig, v string) { o.LocalInference = v }),
		func(cur, base *ApplicationConfig) bool { return cur.LocalInference != base.LocalInference }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if err := ValidateLocalInference(*s.LocalInference); err != nil {
				xlog.Warn("invalid local_inference in runtime settings", "error", err)
				return false
			}
			o.LocalInference = strings.ToLower(strings.TrimSpace(*s.LocalInference))
			return true
		}),

	// MCP connectors: private network addresses are refused unless this is on.
	// Read at each connection, so no restart.
	field("mcp_connectors_allow_private",
		func(s *RuntimeSettings) **bool { return &s.MCPConnectorsAllowPrivate },
		func(o *ApplicationConfig) bool { return o.MCPConnectorsAllowPrivate },
		func(o *ApplicationConfig, v bool) { o.MCPConnectorsAllowPrivate = v }),

	// The built-in web tools of the chats: read at each turn, so no restart.
	// The two switches are stored as the negation, so both tools are on by
	// default.
	field("chats_web_search",
		func(s *RuntimeSettings) **bool { return &s.ChatsWebSearch },
		func(o *ApplicationConfig) bool { return !o.DisableChatsWebSearch },
		func(o *ApplicationConfig, v bool) { o.DisableChatsWebSearch = !v }),
	field("chats_web_fetch",
		func(s *RuntimeSettings) **bool { return &s.ChatsWebFetch },
		func(o *ApplicationConfig) bool { return !o.DisableChatsWebFetch },
		func(o *ApplicationConfig, v bool) { o.DisableChatsWebFetch = !v }),
	// The two built-in groups of LocalAI tools of the chats: read at each
	// turn, so no restart. Stored as the negation, so both are on by default.
	field("chats_localai_client",
		func(s *RuntimeSettings) **bool { return &s.ChatsLocalAIClient },
		func(o *ApplicationConfig) bool { return !o.DisableChatsLocalAIClient },
		func(o *ApplicationConfig, v bool) { o.DisableChatsLocalAIClient = !v }),
	field("chats_localai_admin",
		func(s *RuntimeSettings) **bool { return &s.ChatsLocalAIAdmin },
		func(o *ApplicationConfig) bool { return !o.DisableChatsLocalAIAdmin },
		func(o *ApplicationConfig, v bool) { o.DisableChatsLocalAIAdmin = !v }),
	withApply(field("chats_tool_budget_percent",
		func(s *RuntimeSettings) **int { return &s.ChatsToolBudgetPercent },
		(*ApplicationConfig).EffectiveChatsToolBudgetPercent,
		(*ApplicationConfig).setChatsToolBudgetPercent),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := *s.ChatsToolBudgetPercent
			if !ValidToolBudgetPercent(v) {
				xlog.Warn("invalid chats_tool_budget_percent in runtime settings", "value", v)
				return false
			}
			o.setChatsToolBudgetPercent(v)
			return true
		}),
	// Load the large LocalAI tool groups on demand: read at each turn, so no
	// restart. Empty is auto.
	withApply(field("chats_tool_search",
		func(s *RuntimeSettings) **string { return &s.ChatsToolSearch },
		func(o *ApplicationConfig) string { return o.EffectiveChatsToolSearch() },
		func(o *ApplicationConfig, v string) { o.ChatsToolSearch = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.ToLower(strings.TrimSpace(*s.ChatsToolSearch))
			if !ValidToolSearch(v) {
				xlog.Warn("invalid chats_tool_search in runtime settings", "value", v)
				return false
			}
			o.ChatsToolSearch = v
			return true
		}),
	// Incognito conversations: read at each request, so no restart.
	withApply(field("incognito",
		func(s *RuntimeSettings) **string { return &s.Incognito },
		func(o *ApplicationConfig) string { return string(o.IncognitoPolicy()) },
		func(o *ApplicationConfig, v string) { o.Incognito = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.ToLower(strings.TrimSpace(*s.Incognito))
			if !ValidIncognito(v) {
				xlog.Warn("invalid incognito in runtime settings", "value", v)
				return false
			}
			o.Incognito = v
			return true
		}),
	withApply(field("incognito_max_level",
		func(s *RuntimeSettings) **string { return &s.IncognitoMaxLevel },
		func(o *ApplicationConfig) string { return o.IncognitoMaxLevel().String() },
		func(o *ApplicationConfig, v string) { o.IncognitoMaxLevelName = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.ToLower(strings.TrimSpace(*s.IncognitoMaxLevel))
			if !ValidIncognitoMaxLevel(v) {
				xlog.Warn("invalid incognito_max_level in runtime settings", "value", v)
				return false
			}
			o.IncognitoMaxLevelName = v
			return true
		}),
	// The saved agents as sub-agents of a chat: read at each turn, so no
	// restart. Stored as the negation, so it is on by default.
	field("chats_saved_agents",
		func(s *RuntimeSettings) **bool { return &s.ChatsSavedAgents },
		func(o *ApplicationConfig) bool { return !o.DisableChatsSavedAgents },
		func(o *ApplicationConfig, v bool) { o.DisableChatsSavedAgents = !v }),
	// The work folder of each chat for its scripts, logs and drafts: read at
	// each turn, so no restart. Stored as the negation, so it is on by default.
	field("chats_work_folder",
		func(s *RuntimeSettings) **bool { return &s.ChatsWorkFolder },
		func(o *ApplicationConfig) bool { return !o.DisableChatsWorkFolder },
		func(o *ApplicationConfig, v bool) { o.DisableChatsWorkFolder = !v }),
	// Plugins in the Claude Code plugin format: read by the Plugins service
	// at each request, so no restart.
	field("plugins_user_installs",
		func(s *RuntimeSettings) **bool { return &s.PluginsUserInstalls },
		func(o *ApplicationConfig) bool { return !o.Plugins.DisableUserInstalls },
		func(o *ApplicationConfig, v bool) { o.Plugins.DisableUserInstalls = !v }),
	withApply(fieldEq("plugins_model_tiers",
		func(s *RuntimeSettings) **map[string]string { return &s.PluginsModelTiers },
		func(o *ApplicationConfig) map[string]string { return o.PluginModelTiers() },
		func(o *ApplicationConfig, v map[string]string) { o.Plugins.ModelTiers = maps.Clone(v) },
		func(a, b map[string]string) bool { return maps.Equal(a, b) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			for k, v := range *s.PluginsModelTiers {
				if !slices.Contains(PluginModelTierNames, k) || strings.TrimSpace(v) == "" {
					xlog.Warn("invalid plugins_model_tiers in runtime settings", "tier", k)
					return false
				}
			}
			o.Plugins.ModelTiers = maps.Clone(*s.PluginsModelTiers)
			return true
		}),
	withApply(field("plugins_hook_timeout_seconds",
		func(s *RuntimeSettings) **int { return &s.PluginsHookTimeoutSeconds },
		func(o *ApplicationConfig) int { return o.EffectivePluginHookTimeoutSeconds() },
		func(o *ApplicationConfig, v int) { o.Plugins.HookTimeoutSeconds = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PluginsHookTimeoutSeconds; v < 1 || v > MaxPluginHookTimeoutSeconds {
				xlog.Warn("invalid plugins_hook_timeout_seconds in runtime settings", "value", v)
				return false
			}
			o.Plugins.HookTimeoutSeconds = *s.PluginsHookTimeoutSeconds
			return true
		}),
	withApply(field("plugins_max_bytes",
		func(s *RuntimeSettings) **int64 { return &s.PluginsMaxBytes },
		func(o *ApplicationConfig) int64 { return o.EffectivePluginMaxBytes() },
		func(o *ApplicationConfig, v int64) { o.Plugins.MaxBytes = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.PluginsMaxBytes; v < MinPluginMaxBytes || v > MaxPluginMaxBytes {
				xlog.Warn("invalid plugins_max_bytes in runtime settings", "value", v)
				return false
			}
			o.Plugins.MaxBytes = *s.PluginsMaxBytes
			return true
		}),
	// The text index of the documents in the chats' files: read at each pass
	// of the indexer, so no restart. The switch is stored as the negation, so
	// it is on by default; the snapshot of the cap is the cap that applies.
	field("chats_index_files",
		func(s *RuntimeSettings) **bool { return &s.ChatsIndexFiles },
		func(o *ApplicationConfig) bool { return !o.DisableChatsIndexFiles },
		func(o *ApplicationConfig, v bool) { o.DisableChatsIndexFiles = !v }),
	withApply(field("chats_index_max_text_bytes",
		func(s *RuntimeSettings) **int { return &s.ChatsIndexMaxTextBytes },
		func(o *ApplicationConfig) int { return o.EffectiveChatsIndexMaxTextBytes() },
		func(o *ApplicationConfig, v int) { o.ChatsIndexMaxTextBytes = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsIndexMaxTextBytes; v < MinChatsIndexMaxTextBytes || v > MaxChatsIndexMaxTextBytes {
				xlog.Warn("invalid chats_index_max_text_bytes in runtime settings", "value", v)
				return false
			}
			o.ChatsIndexMaxTextBytes = *s.ChatsIndexMaxTextBytes
			return true
		}),
	withApply(field("blob_cache_size_mib",
		func(s *RuntimeSettings) **int { return &s.BlobCacheSizeMiB },
		func(o *ApplicationConfig) int { return o.BlobCacheSizeMiB },
		func(o *ApplicationConfig, v int) { o.BlobCacheSizeMiB = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.BlobCacheSizeMiB; v < -1 {
				xlog.Warn("invalid blob_cache_size_mib in runtime settings", "value", v)
				return false
			}
			o.BlobCacheSizeMiB = *s.BlobCacheSizeMiB
			return true
		}),
	withApply(field("chats_extract_max_bytes",
		func(s *RuntimeSettings) **int64 { return &s.ChatsExtractMaxBytes },
		func(o *ApplicationConfig) int64 { return o.EffectiveChatsExtractMaxBytes() },
		func(o *ApplicationConfig, v int64) { o.ChatsExtractMaxBytes = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsExtractMaxBytes; v < MinChatsExtractMaxBytes || v > MaxChatsExtractMaxBytes {
				xlog.Warn("invalid chats_extract_max_bytes in runtime settings", "value", v)
				return false
			}
			o.ChatsExtractMaxBytes = *s.ChatsExtractMaxBytes
			return true
		}),
	withApply(field("chats_extract_max_entries",
		func(s *RuntimeSettings) **int { return &s.ChatsExtractMaxEntries },
		func(o *ApplicationConfig) int { return o.EffectiveChatsExtractMaxEntries() },
		func(o *ApplicationConfig, v int) { o.ChatsExtractMaxEntries = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsExtractMaxEntries; v < MinChatsExtractMaxEntries || v > MaxChatsExtractMaxEntries {
				xlog.Warn("invalid chats_extract_max_entries in runtime settings", "value", v)
				return false
			}
			o.ChatsExtractMaxEntries = *s.ChatsExtractMaxEntries
			return true
		}),
	field("chats_extract_7z_rar",
		func(s *RuntimeSettings) **bool { return &s.ChatsExtractSevenZipRar },
		func(o *ApplicationConfig) bool { return o.ChatsExtractSevenZipRar },
		func(o *ApplicationConfig, v bool) { o.ChatsExtractSevenZipRar = v }),
	field("chats_web_searxng_url",
		func(s *RuntimeSettings) **string { return &s.ChatsWebSearXNGURL },
		func(o *ApplicationConfig) string { return o.ChatsWebSearXNGURL },
		func(o *ApplicationConfig, v string) { o.ChatsWebSearXNGURL = strings.TrimSpace(v) }),
	withApply(field("chats_web_search_providers",
		func(s *RuntimeSettings) **string { return &s.ChatsWebSearchProviders },
		func(o *ApplicationConfig) string { return o.ChatsWebSearchProviders },
		func(o *ApplicationConfig, v string) { o.ChatsWebSearchProviders = strings.TrimSpace(v) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsWebSearchProviders)
			if _, err := ParseSearchProviders(v, true); err != nil {
				xlog.Warn("invalid chats_web_search_providers in runtime settings", "value", v, "error", err)
				return false
			}
			o.ChatsWebSearchProviders = v
			return true
		}),
	field("chats_web_allow_private",
		func(s *RuntimeSettings) **bool { return &s.ChatsWebAllowPrivate },
		func(o *ApplicationConfig) bool { return o.ChatsWebAllowPrivate },
		func(o *ApplicationConfig, v bool) { o.ChatsWebAllowPrivate = v }),
	withApply(field("chats_web_ports",
		func(s *RuntimeSettings) **string { return &s.ChatsWebPorts },
		func(o *ApplicationConfig) string { return o.ChatsWebPorts },
		func(o *ApplicationConfig, v string) { o.ChatsWebPorts = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsWebPorts)
			if _, err := ParsePorts(v); err != nil {
				xlog.Warn("invalid chats_web_ports in runtime settings", "value", v, "error", err)
				return false
			}
			o.ChatsWebPorts = v
			return true
		}),

	// The network of the Sandbox commands: read at each check, so no
	// restart. The lists and the presets are checked by the settings
	// endpoint; a bad value in the file is logged and the safe default kept.
	withApply(field("chats_egress_ceiling",
		func(s *RuntimeSettings) **string { return &s.ChatsEgressCeiling },
		func(o *ApplicationConfig) string { return o.ChatsEgressCeiling },
		func(o *ApplicationConfig, v string) { o.ChatsEgressCeiling = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsEgressCeiling)
			if !ValidEgressPreset(v) {
				xlog.Warn("invalid chats_egress_ceiling in runtime settings", "value", v)
				return false
			}
			o.ChatsEgressCeiling = v
			return true
		}),
	withApply(field("chats_egress_default",
		func(s *RuntimeSettings) **string { return &s.ChatsEgressDefault },
		func(o *ApplicationConfig) string { return o.ChatsEgressDefault },
		func(o *ApplicationConfig, v string) { o.ChatsEgressDefault = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsEgressDefault)
			if !ValidEgressPreset(v) {
				xlog.Warn("invalid chats_egress_default in runtime settings", "value", v)
				return false
			}
			o.ChatsEgressDefault = v
			return true
		}),
	field("chats_egress_allow_private",
		func(s *RuntimeSettings) **bool { return &s.ChatsEgressAllowPrivate },
		func(o *ApplicationConfig) bool { return o.ChatsEgressAllowPrivate },
		func(o *ApplicationConfig, v bool) { o.ChatsEgressAllowPrivate = v }),
	field("automations_skip_approvals",
		func(s *RuntimeSettings) **bool { return &s.AutomationsSkipApprovals },
		func(o *ApplicationConfig) bool { return o.AutomationsSkipApprovals },
		func(o *ApplicationConfig, v bool) { o.AutomationsSkipApprovals = v }),
	field("client_jobs_allow_all_tools",
		func(s *RuntimeSettings) **bool { return &s.ClientJobsAllowAllTools },
		func(o *ApplicationConfig) bool { return o.ClientJobsAllowAllTools },
		func(o *ApplicationConfig, v bool) { o.ClientJobsAllowAllTools = v }),
	field("chat_trace_capture",
		func(s *RuntimeSettings) **bool { return &s.ChatTraceCapture },
		func(o *ApplicationConfig) bool { return o.ChatTraceCapture },
		func(o *ApplicationConfig, v bool) { o.ChatTraceCapture = v }),
	withApply(field("chats_egress_ports",
		func(s *RuntimeSettings) **string { return &s.ChatsEgressPorts },
		func(o *ApplicationConfig) string { return o.ChatsEgressPorts },
		func(o *ApplicationConfig, v string) { o.ChatsEgressPorts = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsEgressPorts)
			if _, err := ParseEgressPorts(v); err != nil {
				xlog.Warn("invalid chats_egress_ports in runtime settings", "value", v, "error", err)
				return false
			}
			o.ChatsEgressPorts = v
			return true
		}),
	withApply(field("chats_egress_extra_registries",
		func(s *RuntimeSettings) **string { return &s.ChatsEgressExtraRegistries },
		func(o *ApplicationConfig) string { return o.ChatsEgressExtraRegistries },
		func(o *ApplicationConfig, v string) { o.ChatsEgressExtraRegistries = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsEgressExtraRegistries)
			if _, err := ParseEgressHosts(v); err != nil {
				xlog.Warn("invalid chats_egress_extra_registries in runtime settings", "value", v, "error", err)
				return false
			}
			o.ChatsEgressExtraRegistries = v
			return true
		}),
	withApply(field("chats_egress_allowed_hosts",
		func(s *RuntimeSettings) **string { return &s.ChatsEgressAllowedHosts },
		func(o *ApplicationConfig) string { return o.ChatsEgressAllowedHosts },
		func(o *ApplicationConfig, v string) { o.ChatsEgressAllowedHosts = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			v := strings.TrimSpace(*s.ChatsEgressAllowedHosts)
			// The shape is checked here; the settings endpoint also checks
			// IP literals against the private switch of the same request.
			if _, err := ParseEgressAllowedHosts(v, true); err != nil {
				xlog.Warn("invalid chats_egress_allowed_hosts in runtime settings", "value", v, "error", err)
				return false
			}
			o.ChatsEgressAllowedHosts = v
			return true
		}),
	// The snapshot is the retention that applies, so a page that saves every
	// setting back sends 30 while the setting is unset, not an invalid 0.
	withApply(field("chats_egress_audit_days",
		func(s *RuntimeSettings) **int { return &s.ChatsEgressAuditDays },
		func(o *ApplicationConfig) int { return o.EffectiveChatsEgressAuditDays() },
		func(o *ApplicationConfig, v int) { o.setChatsEgressAuditDays(v) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsEgressAuditDays; v < 1 || v > 365 {
				xlog.Warn("invalid chats_egress_audit_days in runtime settings", "value", v)
				return false
			}
			o.setChatsEgressAuditDays(*s.ChatsEgressAuditDays)
			return true
		}),

	withApply(field("worker_history_retention_days",
		func(s *RuntimeSettings) **int { return &s.WorkerHistoryRetentionDays },
		func(o *ApplicationConfig) int { v, _ := o.EffectiveWorkerHistoryRetention(); return v },
		func(o *ApplicationConfig, v int) { o.setWorkerHistoryRetentionDays(v) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.WorkerHistoryRetentionDays; v < 1 || v > MaxWorkerHistoryDays {
				xlog.Warn("invalid worker_history_retention_days in runtime settings", "value", v)
				return false
			}
			o.setWorkerHistoryRetentionDays(*s.WorkerHistoryRetentionDays)
			return true
		}),
	withApply(field("worker_history_daily_retention_days",
		func(s *RuntimeSettings) **int { return &s.WorkerHistoryDailyRetentionDays },
		func(o *ApplicationConfig) int { _, v := o.EffectiveWorkerHistoryRetention(); return v },
		func(o *ApplicationConfig, v int) { o.setWorkerHistoryDailyRetentionDays(v) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.WorkerHistoryDailyRetentionDays; v < 1 || v > MaxWorkerHistoryDays {
				xlog.Warn("invalid worker_history_daily_retention_days in runtime settings", "value", v)
				return false
			}
			o.setWorkerHistoryDailyRetentionDays(*s.WorkerHistoryDailyRetentionDays)
			return true
		}),

	// The cap on add-on tools one chat is offered: read at each discovery, so
	// no restart. The snapshot is the limit that applies, so the page shows 64
	// while the setting is unset.
	withApply(field("chats_addon_tool_limit",
		func(s *RuntimeSettings) **int { return &s.ChatsAddonToolLimit },
		func(o *ApplicationConfig) int { return o.EffectiveChatsAddonToolLimit() },
		func(o *ApplicationConfig, v int) { o.setChatsAddonToolLimit(v) }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsAddonToolLimit; v < MinChatsAddonToolLimit || v > MaxChatsAddonToolLimit {
				xlog.Warn("invalid chats_addon_tool_limit in runtime settings", "value", v)
				return false
			}
			o.setChatsAddonToolLimit(*s.ChatsAddonToolLimit)
			return true
		}),

	// The step limit of a chat turn: read when a turn starts, so no restart.
	// The snapshot is the limit that applies, so the page shows 40 while the
	// setting is unset.
	withApply(field("chats_max_iterations",
		func(s *RuntimeSettings) **int { return &s.ChatsMaxIterations },
		func(o *ApplicationConfig) int { return o.EffectiveChatsMaxIterations() },
		func(o *ApplicationConfig, v int) { o.ChatsMaxIterations = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsMaxIterations; v < 1 || v > MaxChatsMaxIterations {
				xlog.Warn("invalid chats_max_iterations in runtime settings", "value", v)
				return false
			}
			o.ChatsMaxIterations = *s.ChatsMaxIterations
			return true
		}),

	// The limits of a chat's goal: read when a turn ends, so no restart. The
	// snapshot is the limit that applies.
	withApply(field("chats_goal_max_turns",
		func(s *RuntimeSettings) **int { return &s.ChatsGoalMaxTurns },
		func(o *ApplicationConfig) int { return o.EffectiveChatsGoalMaxTurns() },
		func(o *ApplicationConfig, v int) { o.ChatsGoalMaxTurns = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsGoalMaxTurns; v < 1 || v > MaxChatsGoalMaxTurns {
				xlog.Warn("invalid chats_goal_max_turns in runtime settings", "value", v)
				return false
			}
			o.ChatsGoalMaxTurns = *s.ChatsGoalMaxTurns
			return true
		}),
	withApply(field("chats_goal_max_steps",
		func(s *RuntimeSettings) **int { return &s.ChatsGoalMaxSteps },
		func(o *ApplicationConfig) int { return o.EffectiveChatsGoalMaxSteps() },
		func(o *ApplicationConfig, v int) { o.ChatsGoalMaxSteps = v }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			if v := *s.ChatsGoalMaxSteps; v < 1 || v > MaxChatsGoalMaxSteps {
				xlog.Warn("invalid chats_goal_max_steps in runtime settings", "value", v)
				return false
			}
			o.ChatsGoalMaxSteps = *s.ChatsGoalMaxSteps
			return true
		}),
	// The loops of the chats: read at each use, so no restart. The snapshot
	// is the value that applies.
	withApply(fieldEq("chats_loop_min_interval",
		func(s *RuntimeSettings) **string { return &s.ChatsLoopMinInterval },
		func(o *ApplicationConfig) string { return o.EffectiveChatsLoopMinInterval().String() },
		func(o *ApplicationConfig, v string) {
			if d, err := time.ParseDuration(v); err == nil {
				o.chatsLimitsMu.Lock()
				o.ChatsLoopMinInterval = d
				o.chatsLimitsMu.Unlock()
			}
		},
		func(a, b string) bool { return a == b }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			d, err := time.ParseDuration(strings.TrimSpace(*s.ChatsLoopMinInterval))
			if err != nil || d < MinChatsLoopInterval || d > MaxChatsLoopInterval {
				xlog.Warn("invalid chats_loop_min_interval in runtime settings", "value", *s.ChatsLoopMinInterval)
				return false
			}
			o.chatsLimitsMu.Lock()
			o.ChatsLoopMinInterval = d
			o.chatsLimitsMu.Unlock()
			return true
		}),
	loopIntField("chats_loop_max_runs", MaxChatsLoopMaxRuns,
		func(s *RuntimeSettings) **int { return &s.ChatsLoopMaxRuns },
		(*ApplicationConfig).EffectiveChatsLoopMaxRuns,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsLoopMaxRuns = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_loop_max_per_chat", MaxChatsLoopMaxPerChat,
		func(s *RuntimeSettings) **int { return &s.ChatsLoopMaxPerChat },
		(*ApplicationConfig).EffectiveChatsLoopMaxPerChat,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsLoopMaxPerChat = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_loop_max_per_user", MaxChatsLoopMaxPerUser,
		func(s *RuntimeSettings) **int { return &s.ChatsLoopMaxPerUser },
		(*ApplicationConfig).EffectiveChatsLoopMaxPerUser,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsLoopMaxPerUser = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_loop_daily_runs", MaxChatsLoopDailyRuns,
		func(s *RuntimeSettings) **int { return &s.ChatsLoopDailyRuns },
		(*ApplicationConfig).EffectiveChatsLoopDailyRuns,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsLoopDailyRuns = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_loop_daily_script_checks", MaxChatsLoopDailyScriptChecks,
		func(s *RuntimeSettings) **int { return &s.ChatsLoopDailyScriptChecks },
		(*ApplicationConfig).EffectiveChatsLoopDailyScriptChecks,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsLoopDailyScriptChecks = v
			o.chatsLimitsMu.Unlock()
		}),

	// The triggers of the chats: read at each use, so no restart.
	withApply(fieldEq("chats_trigger_run_limit",
		func(s *RuntimeSettings) **string { return &s.ChatsTriggerRunLimit },
		func(o *ApplicationConfig) string { return o.EffectiveChatsTriggerRunLimit().String() },
		func(o *ApplicationConfig, v string) {
			if d, err := time.ParseDuration(v); err == nil {
				o.chatsLimitsMu.Lock()
				o.ChatsTriggerRunLimit = d
				o.chatsLimitsMu.Unlock()
			}
		},
		func(a, b string) bool { return a == b }),
		func(o *ApplicationConfig, s *RuntimeSettings) bool {
			d, err := time.ParseDuration(strings.TrimSpace(*s.ChatsTriggerRunLimit))
			if err != nil || d < MinChatsTriggerRunLimit || d > MaxChatsTriggerRunLimit {
				xlog.Warn("invalid chats_trigger_run_limit in runtime settings", "value", *s.ChatsTriggerRunLimit)
				return false
			}
			o.chatsLimitsMu.Lock()
			o.ChatsTriggerRunLimit = d
			o.chatsLimitsMu.Unlock()
			return true
		}),
	loopIntField("chats_trigger_max_per_user", MaxChatsTriggerMaxPerUser,
		func(s *RuntimeSettings) **int { return &s.ChatsTriggerMaxPerUser },
		(*ApplicationConfig).EffectiveChatsTriggerMaxPerUser,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsTriggerMaxPerUser = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_trigger_max_daily_cap", MaxChatsTriggerMaxDailyCap,
		func(s *RuntimeSettings) **int { return &s.ChatsTriggerMaxDailyCap },
		(*ApplicationConfig).EffectiveChatsTriggerMaxDailyCap,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsTriggerMaxDailyCap = v
			o.chatsLimitsMu.Unlock()
		}),

	// The agent runs of add-ons: read at each start, so no restart.
	loopIntField("chats_addon_runs_per_hour", MaxChatsAddonRunsPerHour,
		func(s *RuntimeSettings) **int { return &s.ChatsAddonRunsPerHour },
		(*ApplicationConfig).EffectiveChatsAddonRunsPerHour,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsAddonRunsPerHour = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_addon_runs_at_once", MaxChatsAddonRunsAtOnce,
		func(s *RuntimeSettings) **int { return &s.ChatsAddonRunsAtOnce },
		(*ApplicationConfig).EffectiveChatsAddonRunsAtOnce,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsAddonRunsAtOnce = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_agent_runs_at_once", MaxChatsAgentRunsAtOnce,
		func(s *RuntimeSettings) **int { return &s.ChatsAgentRunsAtOnce },
		(*ApplicationConfig).EffectiveChatsAgentRunsAtOnce,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsAgentRunsAtOnce = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_addon_tool_calls_per_hour", MaxChatsAddonToolCallsPerHour,
		func(s *RuntimeSettings) **int { return &s.ChatsAddonToolCallsPerHour },
		(*ApplicationConfig).EffectiveChatsAddonToolCallsPerHour,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsAddonToolCallsPerHour = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_addon_tool_calls_at_once", MaxChatsAddonToolCallsAtOnce,
		func(s *RuntimeSettings) **int { return &s.ChatsAddonToolCallsAtOnce },
		(*ApplicationConfig).EffectiveChatsAddonToolCallsAtOnce,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsAddonToolCallsAtOnce = v
			o.chatsLimitsMu.Unlock()
		}),

	// The files of connector tools: read at each call, so no restart.
	loopIntField("chats_mcp_result_max_files", MaxChatsMCPResultMaxFiles,
		func(s *RuntimeSettings) **int { return &s.ChatsMCPResultMaxFiles },
		(*ApplicationConfig).EffectiveChatsMCPResultMaxFiles,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsMCPResultMaxFiles = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_mcp_result_max_mb", MaxChatsMCPResultMaxMB,
		func(s *RuntimeSettings) **int { return &s.ChatsMCPResultMaxMB },
		(*ApplicationConfig).EffectiveChatsMCPResultMaxMB,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsMCPResultMaxMB = v
			o.chatsLimitsMu.Unlock()
		}),
	loopIntField("chats_mcp_result_total_mb", MaxChatsMCPResultTotalMB,
		func(s *RuntimeSettings) **int { return &s.ChatsMCPResultTotalMB },
		(*ApplicationConfig).EffectiveChatsMCPResultTotalMB,
		func(o *ApplicationConfig, v int) {
			o.chatsLimitsMu.Lock()
			o.ChatsMCPResultTotalMB = v
			o.chatsLimitsMu.Unlock()
		}),

	// Offers from the assistant: stored as the negation for UI clarity. Read
	// at each turn, so no restart.
	field("chats_suggestions",
		func(s *RuntimeSettings) **bool { return &s.ChatsSuggestions },
		func(o *ApplicationConfig) bool { return !o.DisableChatSuggestions },
		func(o *ApplicationConfig, v bool) { o.DisableChatSuggestions = !v }),

	// Pages of shared folders: stored as the negation, like the assistant.
	field("shared_pages_enabled",
		func(s *RuntimeSettings) **bool { return &s.SharedPagesEnabled },
		func(o *ApplicationConfig) bool { return !o.DisableSharedPages },
		func(o *ApplicationConfig, v bool) { o.DisableSharedPages = !v }),

	// Pages that people share: stored as the negation, like shared pages.
	field("user_page_shares_enabled",
		func(s *RuntimeSettings) **bool { return &s.UserPageSharesEnabled },
		func(o *ApplicationConfig) bool { return !o.DisableUserPageShares },
		func(o *ApplicationConfig, v bool) { o.DisableUserPageShares = !v }),

	// The page area of Home: stored as the negation, like shared pages.
	field("home_page_area_enabled",
		func(s *RuntimeSettings) **bool { return &s.HomePageAreaEnabled },
		func(o *ApplicationConfig) bool { return !o.DisablePageArea },
		func(o *ApplicationConfig, v bool) { o.DisablePageArea = !v }),

	// Built-in chat tools: the host-commands mode and the add-on pins.
	field("chats_host_exec",
		func(s *RuntimeSettings) **string { return &s.ChatsHostExec },
		func(o *ApplicationConfig) string { return o.ChatSelectionSnapshot().HostExec },
		func(o *ApplicationConfig, v string) { o.SetChatsHostExec(v) }),
	field("mcp_stdio",
		func(s *RuntimeSettings) **string { return &s.MCPStdio },
		func(o *ApplicationConfig) string { return o.ChatSelectionSnapshot().MCPStdio },
		func(o *ApplicationConfig, v string) { o.SetMCPStdio(v) }),
	fieldEq("chats_tool_providers",
		func(s *RuntimeSettings) **map[string]string { return &s.ChatsToolProviders },
		func(o *ApplicationConfig) map[string]string { return o.ChatSelectionSnapshot().ToolProviders },
		func(o *ApplicationConfig, v map[string]string) { o.SetChatsToolProviders(v) },
		func(a, b map[string]string) bool { return maps.Equal(a, b) }),

	// Branding: the file is the only source (no env/CLI), so it is always
	// authoritative. Without fromFileAlways a restart silently drops the
	// configured instance name and asset filenames.
	field("instance_name",
		func(s *RuntimeSettings) **string { return &s.InstanceName },
		func(o *ApplicationConfig) string { return o.Branding.InstanceName },
		func(o *ApplicationConfig, v string) { o.Branding.InstanceName = v },
		fromFileAlways()),
	field("instance_tagline",
		func(s *RuntimeSettings) **string { return &s.InstanceTagline },
		func(o *ApplicationConfig) string { return o.Branding.InstanceTagline },
		func(o *ApplicationConfig, v string) { o.Branding.InstanceTagline = v },
		fromFileAlways()),
	field("logo_file",
		func(s *RuntimeSettings) **string { return &s.LogoFile },
		func(o *ApplicationConfig) string { return o.Branding.LogoFile },
		func(o *ApplicationConfig, v string) { o.Branding.LogoFile = v },
		fromFileAlways()),
	field("logo_horizontal_file",
		func(s *RuntimeSettings) **string { return &s.LogoHorizontalFile },
		func(o *ApplicationConfig) string { return o.Branding.LogoHorizontalFile },
		func(o *ApplicationConfig, v string) { o.Branding.LogoHorizontalFile = v },
		fromFileAlways()),
	field("favicon_file",
		func(s *RuntimeSettings) **string { return &s.FaviconFile },
		func(o *ApplicationConfig) string { return o.Branding.FaviconFile },
		func(o *ApplicationConfig, v string) { o.Branding.FaviconFile = v },
		fromFileAlways()),
	field("default_language",
		func(s *RuntimeSettings) **string { return &s.DefaultLanguage },
		func(o *ApplicationConfig) string { return o.Branding.DefaultLanguage },
		func(o *ApplicationConfig, v string) { o.Branding.DefaultLanguage = v },
		fromFileAlways()),

	field("mitm_listen",
		func(s *RuntimeSettings) **string { return &s.MITMListen },
		func(o *ApplicationConfig) string { return o.MITMListen },
		func(o *ApplicationConfig, v string) { o.MITMListen = v }),

	// PII default detectors: cloned on both directions so callers can't
	// alias the live config's slice.
	fieldEq("pii_default_detectors",
		func(s *RuntimeSettings) **[]string { return &s.PIIDefaultDetectors },
		func(o *ApplicationConfig) []string { return append([]string(nil), o.PIIDefaultDetectors...) },
		func(o *ApplicationConfig, v []string) { o.PIIDefaultDetectors = append([]string(nil), v...) },
		slices.Equal),
}
