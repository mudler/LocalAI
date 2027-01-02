package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// SettingScope says where a runtime setting lives when several frontends
// serve one cluster (distributed mode). In standalone mode every setting
// lives in runtime_settings.json, as before.
type SettingScope int

const (
	// ScopeClusterMemory: one value for the cluster, in the memory settings
	// document of the cluster settings (MemorySettingKeys).
	ScopeClusterMemory SettingScope = iota + 1
	// ScopeCluster: one value for the cluster, in the runtime settings
	// document of the cluster settings. A save through any frontend is in
	// force on every frontend.
	ScopeCluster
	// ScopeInstance: each frontend keeps its own value in its own
	// runtime_settings.json. The reason is in instanceSettingReasons.
	ScopeInstance
	// ScopeAssetOwned: not set through /api/settings at all; another
	// endpoint owns the value (the branding asset file names).
	ScopeAssetOwned
)

// instanceSettingReasons are the settings each frontend keeps for itself,
// with the reason. They describe the process or the host it runs on, not
// what a user of the cluster may do.
var instanceSettingReasons = map[string]string{
	"threads":                           "the default thread count follows the cores of the host",
	"artifact_download_concurrency":     "limits this process's own downloads",
	"max_concurrent_backend_operations": "limits this process's own backend operations",
	"max_concurrent_model_operations":   "limits this process's own model operations",
	"prefer_development_backends":       "read once at the start of the process by its backend resolver",
	"debug":                             "the log level of this process",
	"enable_backend_logging":            "captures the output of the backends this process starts",
	"backend_logs_persist":              "stores the output of the backends this process starts on this host's disk",
	"backend_logs_max_size_mb":          "the size of a store on this host's disk",
	"backend_logs_retention_days":       "the age limit of a store on this host's disk",
	"enable_tracing":                    "each frontend keeps its own in-memory trace buffer",
	"tracing_max_items":                 "the size of this frontend's trace buffer",
	"tracing_max_body_bytes":            "the size of this frontend's trace buffer",
	"vram_persistent_cache":             "a cache on this host's disk",
	"blob_cache_size_mib":               "the size of a cache on this host's disk",
	"collections_db_path":               "a path on this host's disk",
	"mitm_listen":                       "the address of a listener on this host",
	"p2p_relays":                        "the relay manager of each frontend's P2P host probes and saves this list; a shared peer identity takes it to the frontend that takes it over",
	"p2p_relay_paired":                  "follows p2p_relays, which each frontend keeps",
	"p2p_relay_mode":                    "whether this host serves as a relay depends on its own reachability and bandwidth",
	"p2p_relay_rate_limit":              "the bandwidth this host gives to its relay",
	"p2p_mdns":                          "announces this host on its own local network",
}

// clusterSettingKeys are the ScopeCluster settings: what users and clients
// of the cluster may do or see, the same whichever frontend serves them.
var clusterSettingKeys = []string{
	// Who may call the API, and from which origins.
	"api_keys", "cors", "csrf", "cors_allow_origins",
	// Model sources and defaults.
	"official_libraries", "auto_upgrade_backends", "auto_upgrade_addons", "keep_previous_versions",
	"galleries", "backend_galleries", "autoload_galleries", "autoload_backend_galleries",
	"context_size", "f16", "open_responses_store_ttl",
	"distributed_disk_headroom_check", "local_inference", "pii_default_detectors",
	// The history of the workers is one for the cluster, and so is its cleanup.
	"worker_history_retention_days", "worker_history_daily_retention_days",
	// Collections.
	"collections_enabled", "collections_default_model", "collections_embedding_model", "collections_reranker_model",
	"collections_max_chunking_size", "collections_chunk_overlap",
	"collections_vector_engine", "collections_database_url",
	// Chats: models, tools, network, limits and sharing.
	"chats_vision_model", "chats_transcription_model",
	"mcp_connectors_allow_private",
	"chats_web_search", "chats_web_fetch", "chats_web_searxng_url", "chats_web_search_providers",
	"chats_web_allow_private", "chats_web_ports",
	"chats_localai_client", "chats_localai_admin", "chats_tool_search", "chats_tool_budget_percent",
	"incognito", "incognito_max_level", "client_jobs_allow_all_tools", "chat_trace_capture", "automations_skip_approvals",
	"chats_egress_ceiling", "chats_egress_default", "chats_egress_allow_private", "chats_egress_ports",
	"chats_egress_extra_registries", "chats_egress_allowed_hosts", "chats_egress_audit_days",
	"chats_max_iterations", "chats_addon_tool_limit", "chats_goal_max_turns", "chats_goal_max_steps",
	"chats_loop_min_interval", "chats_loop_max_runs", "chats_loop_max_per_chat", "chats_loop_max_per_user",
	"chats_loop_daily_runs", "chats_loop_daily_script_checks",
	"chats_trigger_run_limit", "chats_trigger_max_per_user", "chats_trigger_max_daily_cap",
	"chats_addon_runs_per_hour", "chats_addon_runs_at_once", "chats_agent_runs_at_once",
	"chats_addon_tool_calls_per_hour", "chats_addon_tool_calls_at_once",
	"chats_mcp_result_max_files", "chats_mcp_result_max_mb", "chats_mcp_result_total_mb",
	"chats_saved_agents", "plugins_user_installs", "plugins_model_tiers",
	"plugins_hook_timeout_seconds", "plugins_max_bytes",
	"chats_work_folder", "chats_index_files", "chats_index_max_text_bytes",
	"chats_extract_max_bytes", "chats_extract_max_entries", "chats_extract_7z_rar",
	"chats_suggestions", "shared_pages_enabled", "user_page_shares_enabled", "home_page_area_enabled",
	"chats_host_exec", "chats_tool_providers", "mcp_stdio",
	// P2P: whether every frontend runs a host, and how it is found. Each
	// frontend still has its own identity and host.
	"p2p_mode", "p2p_public_dht", "p2p_bootstrap_peers",
	// Branding text.
	"instance_name", "instance_tagline", "default_language",
}

// assetOwnedSettings are written only by /api/branding/asset/{kind}.
var assetOwnedSettings = []string{"logo_file", "logo_horizontal_file", "favicon_file"}

// SettingScopeOf returns the scope of the runtime setting with JSON name key,
// and false for a name that is not a runtime setting or is not classified.
func SettingScopeOf(key string) (SettingScope, bool) {
	if !slices.Contains(runtimeSettingNames(), key) {
		return 0, false
	}
	switch {
	case slices.Contains(MemorySettingKeys, key):
		return ScopeClusterMemory, true
	case slices.Contains(assetOwnedSettings, key):
		return ScopeAssetOwned, true
	case instanceSettingReasons[key] != "":
		return ScopeInstance, true
	case slices.Contains(clusterSettingKeys, key):
		return ScopeCluster, true
	}
	// Not classified: the guard test fails. Until then it stays on the
	// frontend, as every setting did before the cluster settings.
	return 0, false
}

// InstanceSettingReason is why a ScopeInstance setting is per frontend.
func InstanceSettingReason(key string) string { return instanceSettingReasons[key] }

// runtimeSettingNames lists the JSON names of the RuntimeSettings fields.
func runtimeSettingNames() []string {
	t := reflect.TypeFor[RuntimeSettings]()
	out := make([]string, 0, t.NumField())
	for i := range t.NumField() {
		out = append(out, jsonName(t.Field(i)))
	}
	return out
}

// ClusterSettingKeys are the ScopeCluster settings.
func ClusterSettingKeys() []string {
	var out []string
	for _, k := range runtimeSettingNames() {
		if s, _ := SettingScopeOf(k); s == ScopeCluster {
			out = append(out, k)
		}
	}
	return out
}

// SplitClusterSettings splits s into its ScopeCluster settings and the rest
// (memory, instance and asset-owned settings). Both keep only the fields
// that s sets.
func SplitClusterSettings(s RuntimeSettings) (cluster, rest RuntimeSettings) {
	keys := ClusterSettingKeys()
	src := reflect.ValueOf(s)
	cl := reflect.ValueOf(&cluster).Elem()
	oth := reflect.ValueOf(&rest).Elem()
	t := src.Type()
	for i := range t.NumField() {
		if slices.Contains(keys, jsonName(t.Field(i))) {
			cl.Field(i).Set(src.Field(i))
		} else {
			oth.Field(i).Set(src.Field(i))
		}
	}
	return cluster, rest
}

// EnvClusterSettings returns the ScopeCluster settings that env or CLI flags
// set on o (the ones that differ from an option-less run). In distributed
// mode they seed the cluster document. API keys from the environment are
// not among them: they stay on the frontend that has them and are merged
// with the cluster's keys there, so they never reach the database.
func EnvClusterSettings(o *ApplicationConfig) RuntimeSettings {
	baseline := DefaultRuntimeBaseline()
	keys := ClusterSettingKeys()
	var out RuntimeSettings
	for _, f := range runtimeSettingsFields {
		if f.snapshotOnly || !slices.ContainsFunc(f.jsonNames, func(n string) bool { return slices.Contains(keys, n) }) {
			continue
		}
		if f.envSet(o, baseline) || slices.ContainsFunc(f.jsonNames, func(n string) bool { return slices.Contains(o.ExplicitSettings, n) }) {
			f.snapshot(o, &out)
		}
	}
	return out
}

// UnsafeSeeds returns the security settings of s (a frontend's file or env
// offered to a cluster document that does not hold them yet) whose value is
// not stricter than the default. One frontend must not turn such a value on
// for the whole cluster: the cluster keeps the default until an
// administrator changes it in Settings. A value equal to the default is
// returned too: storing it changes nothing but would keep out the stricter
// value of a frontend that starts later.
func UnsafeSeeds(s RuntimeSettings) RuntimeSettings {
	def := DefaultRuntimeBaseline().ToRuntimeSettings()
	var out RuntimeSettings
	sv, dv := reflect.ValueOf(s), reflect.ValueOf(def)
	ov := reflect.ValueOf(&out).Elem()
	t := sv.Type()
	for i := range t.NumField() {
		rank := securityRank[jsonName(t.Field(i))]
		if rank == nil || sv.Field(i).IsNil() || dv.Field(i).IsNil() {
			continue
		}
		if rank(onlyField(s, i)) <= rank(onlyField(def, i)) {
			ov.Field(i).Set(sv.Field(i))
		}
	}
	return out
}

// AddonOwnerSettingKeys are the settings that the add-on owner holds when
// add-ons are enabled: its host settings store is their only authority, in
// combined and in distributed mode. They never go through a frontend's
// runtime_settings.json or the cluster settings then.
var AddonOwnerSettingKeys = []string{
	"chats_egress_ceiling", "chats_egress_default", "chats_egress_allow_private",
	"chats_egress_ports", "chats_egress_extra_registries", "chats_egress_allowed_hosts",
	"chats_tool_providers", "auto_upgrade_addons",
}

// SplitAddonOwnerSettings splits s into the settings of the add-on owner
// (AddonOwnerSettingKeys) and the rest.
func SplitAddonOwnerSettings(s RuntimeSettings) (owner, rest RuntimeSettings) {
	sv := reflect.ValueOf(s)
	ov, rv := reflect.ValueOf(&owner).Elem(), reflect.ValueOf(&rest).Elem()
	t := sv.Type()
	for i := range t.NumField() {
		if slices.Contains(AddonOwnerSettingKeys, jsonName(t.Field(i))) {
			ov.Field(i).Set(sv.Field(i))
		} else {
			rv.Field(i).Set(sv.Field(i))
		}
	}
	return owner, rest
}

// WithoutSettings returns s without the fields that drop sets.
func WithoutSettings(s, drop RuntimeSettings) RuntimeSettings {
	sv := reflect.ValueOf(&s).Elem()
	dv := reflect.ValueOf(drop)
	for i := range dv.NumField() {
		if !dv.Field(i).IsNil() {
			sv.Field(i).Set(reflect.Zero(sv.Field(i).Type()))
		}
	}
	return s
}

// securityRank orders the values of the settings that guard the instance: a
// higher rank is stricter. When two sources disagree on one of these (two
// frontends' files at the first start in a cluster, or the environment of a
// frontend and the cluster document), the stricter value wins, so joining
// the cluster never silently loosens a frontend.
var securityRank = map[string]func(RuntimeSettings) int{
	"api_keys": func(s RuntimeSettings) int { return boolRank(len(*s.ApiKeys) > 0) },
	// Empty is off with accounts and ask without: at least as strict as
	// ask in both cases, and looser than off in one.
	"chats_host_exec": func(s RuntimeSettings) int {
		return map[string]int{"on": 0, "ask": 1, "": 2, "off": 3}[*s.ChatsHostExec]
	},
	// Empty is admin with accounts and on without: between on and admin.
	"mcp_stdio": func(s RuntimeSettings) int {
		return map[string]int{"on": 0, "": 1, "admin": 2, "off": 3}[*s.MCPStdio]
	},
	"chats_egress_ceiling":         func(s RuntimeSettings) int { return egressRank(*s.ChatsEgressCeiling) },
	"chats_egress_default":         func(s RuntimeSettings) int { return egressRank(*s.ChatsEgressDefault) },
	"chats_egress_allow_private":   func(s RuntimeSettings) int { return boolRank(!*s.ChatsEgressAllowPrivate) },
	"chats_web_allow_private":      func(s RuntimeSettings) int { return boolRank(!*s.ChatsWebAllowPrivate) },
	"mcp_connectors_allow_private": func(s RuntimeSettings) int { return boolRank(!*s.MCPConnectorsAllowPrivate) },
	"chats_localai_admin":          func(s RuntimeSettings) int { return boolRank(!*s.ChatsLocalAIAdmin) },
	"client_jobs_allow_all_tools":  func(s RuntimeSettings) int { return boolRank(!*s.ClientJobsAllowAllTools) },
	"chat_trace_capture":           func(s RuntimeSettings) int { return boolRank(!*s.ChatTraceCapture) },
	"automations_skip_approvals":   func(s RuntimeSettings) int { return boolRank(!*s.AutomationsSkipApprovals) },
	"plugins_user_installs":        func(s RuntimeSettings) int { return boolRank(!*s.PluginsUserInstalls) },
	"shared_pages_enabled":         func(s RuntimeSettings) int { return boolRank(!*s.SharedPagesEnabled) },
	"user_page_shares_enabled":     func(s RuntimeSettings) int { return boolRank(!*s.UserPageSharesEnabled) },
	// cors on registers only the allowlist of cors_allow_origins (or no
	// CORS middleware when it is empty); off allows every origin.
	"cors": func(s RuntimeSettings) int { return boolRank(*s.CORS) },
	// The "csrf" setting carries DisableCSRF: false keeps the protection on.
	"csrf": func(s RuntimeSettings) int { return boolRank(!*s.CSRF) },
	"p2p_mode": func(s RuntimeSettings) int {
		return map[P2PMode]int{P2PModeShare: 0, P2PModeConnect: 1, P2PModeOff: 2}[P2PSettings{Mode: *s.P2PMode}.EffectiveMode()]
	},
	"p2p_public_dht": func(s RuntimeSettings) int { return boolRank(!*s.P2PPublicDHT) },
}

func boolRank(strict bool) int {
	if strict {
		return 1
	}
	return 0
}

// egressRank ranks an egress preset; empty is the default, off.
func egressRank(v string) int {
	return map[string]int{"all": 0, "registries": 1, "off": 2, "": 2}[v]
}

// SecuritySettingKeys are the settings whose values have a strictness order.
func SecuritySettingKeys() []string {
	out := make([]string, 0, len(securityRank))
	for _, k := range runtimeSettingNames() {
		if securityRank[k] != nil {
			out = append(out, k)
		}
	}
	return out
}

// StricterSettings returns the security settings that local sets to a value
// stricter than the one in doc, for the keys both set. Applied over doc they
// tighten it to local.
func StricterSettings(local, doc RuntimeSettings) RuntimeSettings {
	var out RuntimeSettings
	lv, dv := reflect.ValueOf(local), reflect.ValueOf(doc)
	ov := reflect.ValueOf(&out).Elem()
	t := lv.Type()
	for i := range t.NumField() {
		rank := securityRank[jsonName(t.Field(i))]
		if rank == nil || lv.Field(i).IsNil() || dv.Field(i).IsNil() {
			continue
		}
		if rank(onlyField(local, i)) > rank(onlyField(doc, i)) {
			ov.Field(i).Set(lv.Field(i))
		}
	}
	return out
}

// onlyField is s with only its field i set, for a rank function.
func onlyField(s RuntimeSettings, i int) RuntimeSettings {
	var out RuntimeSettings
	reflect.ValueOf(&out).Elem().Field(i).Set(reflect.ValueOf(s).Field(i))
	return out
}

// DifferingSettings lists the keys that a and b both set to different values.
func DifferingSettings(a, b RuntimeSettings) []string {
	var out []string
	av, bv := reflect.ValueOf(a), reflect.ValueOf(b)
	t := av.Type()
	for i := range t.NumField() {
		if av.Field(i).IsNil() || bv.Field(i).IsNil() {
			continue
		}
		x, _ := json.Marshal(av.Field(i).Interface())
		y, _ := json.Marshal(bv.Field(i).Interface())
		if string(x) != string(y) {
			out = append(out, jsonName(t.Field(i)))
		}
	}
	return out
}

// ChangedSettings returns the fields of next that prev does not set or sets
// to another value. A frontend applies a new cluster document through it, so
// a revision that changes one setting does not restart the services of the
// others.
func ChangedSettings(prev, next RuntimeSettings) RuntimeSettings {
	var out RuntimeSettings
	pv, nv := reflect.ValueOf(prev), reflect.ValueOf(next)
	ov := reflect.ValueOf(&out).Elem()
	for i := range nv.NumField() {
		if nv.Field(i).IsNil() {
			continue
		}
		if !pv.Field(i).IsNil() {
			x, _ := json.Marshal(pv.Field(i).Interface())
			y, _ := json.Marshal(nv.Field(i).Interface())
			if string(x) == string(y) {
				continue
			}
		}
		ov.Field(i).Set(nv.Field(i))
	}
	return out
}

// clusterSettingsCacheFile holds, on each frontend of a cluster, the last
// cluster runtime document it applied. A frontend that starts while the
// database is unreachable runs with it rather than with built-in defaults,
// which could be looser (no API keys, for one).
const clusterSettingsCacheFile = "cluster_settings_cache.json"

// HasClusterSettingsCache reports whether this frontend holds a cache of the
// cluster document, that is whether it has started in a cluster before.
func (o *ApplicationConfig) HasClusterSettingsCache() bool {
	if o.DynamicConfigsDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(o.DynamicConfigsDir, clusterSettingsCacheFile))
	return err == nil
}

// ReadClusterSettingsCache returns the cached cluster runtime document, or
// the zero value when there is none.
func (o *ApplicationConfig) ReadClusterSettingsCache() (RuntimeSettings, error) {
	var s RuntimeSettings
	if o.DynamicConfigsDir == "" {
		return s, nil
	}
	data, err := os.ReadFile(filepath.Join(o.DynamicConfigsDir, clusterSettingsCacheFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	cluster, _ := SplitClusterSettings(s)
	return cluster, nil
}

// WriteClusterSettingsCache stores the cluster runtime document this
// frontend applied. It can hold API keys, so only the owner may read it.
func (o *ApplicationConfig) WriteClusterSettingsCache(doc RuntimeSettings) error {
	if o.DynamicConfigsDir == "" {
		return nil
	}
	cluster, _ := SplitClusterSettings(doc)
	data, err := json.MarshalIndent(cluster, "", "  ") // #nosec G117 -- same content and mode as runtime_settings.json
	if err != nil {
		return err
	}
	// Replace the file, so a reader never sees half of it and a file left
	// with a wider mode becomes private.
	return atomicfile.Write(filepath.Join(o.DynamicConfigsDir, clusterSettingsCacheFile), data, 0o600)
}
