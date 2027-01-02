// SPDX-License-Identifier: MIT
package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The desktop launcher (launcher/) offers the options of `local-ai run` as
// settings. It reads them from a generated file, so a new flag cannot be
// missed. Regenerate the file after a change to the flags:
//
//	UPDATE_LAUNCHER_OPTIONS=1 go test ./core/cli/ -ginkgo.focus='launcher options'
//
// Then give the new option a place in launcher/src/core/serverSettings.ts.
const launcherOptionsFile = "../../launcher/src/core/serverOptions.generated.json"

type launcherOption struct {
	Flag    string   `json:"flag"`
	Env     []string `json:"env,omitempty"`
	Type    string   `json:"type"`
	Default string   `json:"default,omitempty"`
	Enum    []string `json:"enum,omitempty"`
	// Sep is false when a list flag does not split its value at commas.
	Sep    *bool  `json:"splitsCommas,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	Group  string `json:"group,omitempty"`
	Help   string `json:"help"`
	// Secret values go to the server in its environment, never on the command line.
	Secret bool `json:"secret,omitempty"`
	// RuntimeKey is the field of runtime_settings.json that holds this
	// setting. The launcher writes that field and passes neither the flag nor
	// the variable: both would win over the file and lock the setting in the
	// web app. Inverted: the field is the negation of the flag.
	RuntimeKey string `json:"runtimeKey,omitempty"`
	Inverted   bool   `json:"inverted,omitempty"`
}

// Flags whose value is a credential.
var launcherSecretFlags = []string{
	"api-keys", "hf-token", "auth-database-url", "git-hub-client-secret", "oidc-client-secret",
	"auth-api-key-hmac-secret", "smtp-password", "collections-api-key", "collections-database-url",
	"storage-access-key", "storage-secret-key", "prompt-cache-storage-access-key", "prompt-cache-storage-secret-key", "registration-token", "nats-account-seed",
	"nats-service-jwt", "nats-service-seed",
	// Hidden legacy names.
	"agent-pool-api-key", "agent-pool-database-url",
}

// Flags that look like a credential by name and are not one: paths and durations.
var launcherNotSecretFlags = []string{
	"tls-key", "nats-tls-key", "default-api-key-expiry", "nats-worker-jwtttl",
	"disable-api-key-requirement-for-http-get", "use-subtle-key-comparison",
	"prompt-cache-disk-min-tokens",
}

// flag name -> runtime_settings.json field. A leading "!" marks a field that
// is the negation of the flag.
var launcherRuntimeFlags = map[string]string{
	"api-keys":                             "api_keys",
	"artifact-download-concurrency":        "artifact_download_concurrency",
	"auto-upgrade-addons":                  "auto_upgrade_addons",
	"auto-upgrade-backends":                "auto_upgrade_backends",
	"autoload-backend-galleries":           "autoload_backend_galleries",
	"autoload-galleries":                   "autoload_galleries",
	"automations-skip-approvals":           "automations_skip_approvals",
	"backend-galleries":                    "backend_galleries",
	"backend-logs-max-size-mb":             "backend_logs_max_size_mb",
	"backend-logs-persist":                 "backend_logs_persist",
	"backend-logs-retention-days":          "backend_logs_retention_days",
	"blob-cache-size-mib":                  "blob_cache_size_mib",
	"chats-host-exec":                      "chats_host_exec",
	"mcp-stdio":                            "mcp_stdio",
	"collections-chunk-overlap":            "collections_chunk_overlap",
	"collections-database-url":             "collections_database_url",
	"collections-db-path":                  "collections_db_path",
	"collections-default-model":            "collections_default_model",
	"collections-embedding-model":          "collections_embedding_model",
	"collections-reranker-model":           "collections_reranker_model",
	"collections-max-chunking-size":        "collections_max_chunking_size",
	"collections-vector-engine":            "collections_vector_engine",
	"context-size":                         "context_size",
	"cors":                                 "cors",
	"cors-allow-origins":                   "cors_allow_origins",
	"debug":                                "debug",
	"default-language":                     "default_language",
	"disable-collections":                  "!collections_enabled",
	"disable-csrf":                         "csrf",
	"disable-page-area":                    "!home_page_area_enabled",
	"disable-shared-pages":                 "!shared_pages_enabled",
	"disable-user-page-shares":             "!user_page_shares_enabled",
	"distributed-disk-headroom-check":      "distributed_disk_headroom_check",
	"distributed-memory-eviction":          "distributed_memory_eviction",
	"enable-memory-reclaimer":              "memory_reclaimer_enabled",
	"enable-tracing":                       "enable_tracing",
	"enable-watchdog-busy":                 "watchdog_busy_enabled",
	"enable-watchdog-idle":                 "watchdog_idle_enabled",
	"f16":                                  "f16",
	"force-eviction-when-busy":             "force_eviction_when_busy",
	"galleries":                            "galleries",
	"incognito":                            "incognito",
	"incognito-max-level":                  "incognito_max_level",
	"local-inference":                      "local_inference",
	"keep-previous-versions":               "keep_previous_versions",
	"lru-eviction-max-retries":             "lru_eviction_max_retries",
	"lru-eviction-retry-interval":          "lru_eviction_retry_interval",
	"max-active-backends":                  "max_active_backends",
	"max-concurrent-backend-operations":    "max_concurrent_backend_operations",
	"max-concurrent-model-operations":      "max_concurrent_model_operations",
	"memory-reclaimer-threshold":           "memory_reclaimer_threshold",
	"mitm-listen":                          "mitm_listen",
	"model-swap":                           "model_swap",
	"official-libraries":                   "official_libraries",
	"open-responses-store-ttl":             "open_responses_store_ttl",
	"p2p-bootstrap":                        "p2p_bootstrap_peers",
	"p2p-mode":                             "p2p_mode",
	"p2p-relay":                            "p2p_relays",
	"pii-default-detectors":                "pii_default_detectors",
	"prefer-development-backends":          "prefer_development_backends",
	"prompt-cache-cluster":                 "prompt_cache_cluster",
	"prompt-cache-cluster-max-size-mi-b":   "prompt_cache_cluster_max_size_mib",
	"prompt-cache-cluster-upload-mbps":     "prompt_cache_cluster_upload_mbps",
	"prompt-cache-cluster-user-quota-mi-b": "prompt_cache_cluster_user_quota_mib",
	"prompt-cache-disk":                    "prompt_cache_disk",
	"prompt-cache-disk-critical-free-mi-b": "prompt_cache_disk_critical_free_mib",
	"prompt-cache-disk-reclaim":            "prompt_cache_disk_reclaim",
	"prompt-cache-disk-reclaim-dry-run":    "prompt_cache_disk_reclaim_dry_run",
	"prompt-cache-disk-low-free-mi-b":      "prompt_cache_disk_low_free_mib",
	"prompt-cache-disk-max-size-mi-b":      "prompt_cache_disk_max_size_mib",
	"prompt-cache-disk-min-tokens":         "prompt_cache_disk_min_tokens",
	"prompt-cache-disk-shared":             "prompt_cache_disk_shared",
	"prompt-cache-disk-ttl":                "prompt_cache_disk_ttl",
	"prompt-cache-disk-user-quota-mi-b":    "prompt_cache_disk_user_quota_mib",
	"reclaim-interval":                     "reclaim_interval",
	"reclaim-models-enabled":               "reclaim_models_enabled",
	"reclaim-models-max-size":              "reclaim_models_max_size",
	"reclaim-models-min-free":              "reclaim_models_min_free",
	"reclaim-models-ttl":                   "reclaim_models_ttl",
	"reclaim-models-policy":                "reclaim_models_policy",
	"reclaim-outputs-enabled":              "reclaim_outputs_enabled",
	"reclaim-outputs-max-size":             "reclaim_outputs_max_size",
	"reclaim-outputs-min-free":             "reclaim_outputs_min_free",
	"reclaim-outputs-ttl":                  "reclaim_outputs_ttl",
	"reclaim-outputs-policy":               "reclaim_outputs_policy",
	"reclaim-staging-enabled":              "reclaim_staging_enabled",
	"reclaim-staging-max-size":             "reclaim_staging_max_size",
	"reclaim-staging-min-free":             "reclaim_staging_min_free",
	"reclaim-staging-ttl":                  "reclaim_staging_ttl",
	"reclaim-staging-policy":               "reclaim_staging_policy",
	"single-active-backend":                "single_backend",
	"size-aware-eviction":                  "size_aware_eviction",
	"vram-requirement-eviction":            "vram_requirement_eviction",
	"threads":                              "threads",
	"tracing-max-body-bytes":               "tracing_max_body_bytes",
	"tracing-max-items":                    "tracing_max_items",
	"vram-budget":                          "vram_budget",
	"vram-persistent-cache":                "vram_persistent_cache",
	"watchdog-busy-timeout":                "watchdog_busy_timeout",
	"watchdog-idle-timeout":                "watchdog_idle_timeout",
	"watchdog-interval":                    "watchdog_interval",
	"worker-history-daily-retention-days":  "worker_history_daily_retention_days",
	"worker-history-retention-days":        "worker_history_retention_days",
}

// Fields of runtime_settings.json that no flag sets: the web app owns them.
var launcherNoFlagRuntimeKeys = []string{
	"watchdog_enabled",
	"enable_backend_logging",
	"p2p_public_dht",
	"p2p_relay_paired",
	"p2p_relay_mode",
	"p2p_relay_rate_limit",
	"p2p_mdns",
	"chats_vision_model",
	"chats_transcription_model",
	"mcp_connectors_allow_private",
	"chats_web_search",
	"chats_web_fetch",
	"chats_web_searxng_url",
	"chats_web_search_providers",
	"chats_web_allow_private",
	"chats_web_ports",
	"chats_localai_client",
	"chats_localai_admin",
	"chats_tool_search",
	"chats_tool_budget_percent",
	"client_jobs_allow_all_tools",
	"chat_trace_capture",
	"chats_egress_ceiling",
	"chats_egress_default",
	"chats_egress_allow_private",
	"chats_egress_ports",
	"chats_egress_extra_registries",
	"chats_egress_allowed_hosts",
	"chats_egress_audit_days",
	"chats_max_iterations",
	"chats_addon_tool_limit",
	"chats_goal_max_turns",
	"chats_goal_max_steps",
	"chats_loop_min_interval",
	"chats_loop_max_runs",
	"chats_loop_max_per_chat",
	"chats_loop_max_per_user",
	"chats_loop_daily_runs",
	"chats_loop_daily_script_checks",
	"chats_trigger_run_limit",
	"chats_trigger_max_per_user",
	"chats_trigger_max_daily_cap",
	"chats_addon_runs_per_hour",
	"chats_addon_runs_at_once",
	"chats_agent_runs_at_once",
	"chats_addon_tool_calls_per_hour",
	"chats_addon_tool_calls_at_once",
	"chats_mcp_result_max_files",
	"chats_mcp_result_max_mb",
	"chats_mcp_result_total_mb",
	"chats_saved_agents",
	"plugins_user_installs",
	"plugins_model_tiers",
	"plugins_hook_timeout_seconds",
	"plugins_max_bytes",
	"chats_work_folder",
	"chats_index_files",
	"chats_index_max_text_bytes",
	"chats_extract_max_bytes",
	"chats_extract_max_entries",
	"chats_extract_7z_rar",
	"chats_suggestions",
	"chats_tool_providers",
	"instance_name",
	"instance_tagline",
	"logo_file",
	"logo_horizontal_file",
	"favicon_file",
}

func launcherOptions() []launcherOption {
	vars := KongVars(system.DefaultDirs{Base: "<base>", SystemBackends: "<system-backends>"})
	vars["generatedcontentpath"] = "<generated>"
	vars["uploadpath"] = "<uploads>"
	vars["galleries"] = ""
	vars["backends"] = ""
	vars["version"] = ""
	var cli struct {
		Run RunCMD `cmd:""`
	}
	// The global flags of CLI, then the flags of the run command.
	root := reflect.TypeOf(CLI)
	global, ok := root.FieldByName("Context")
	Expect(ok).To(BeTrue())
	globals := reflect.New(global.Type).Interface()
	app, err := kong.New(&cli, vars, kong.Embed(globals))
	Expect(err).NotTo(HaveOccurred())

	var out []launcherOption
	for _, node := range app.Model.Children {
		for _, group := range node.AllFlags(false) {
			for _, f := range group {
				if f.Name == "help" {
					continue
				}
				t := f.Target.Type()
				for t.Kind() == reflect.Pointer {
					t = t.Elem()
				}
				o := launcherOption{Flag: f.Name, Env: f.Envs, Default: f.Default, Hidden: f.Hidden, Help: f.Help}
				switch {
				case t == reflect.TypeOf(time.Duration(0)):
					o.Type = "duration"
				case t.Kind() == reflect.Bool:
					o.Type = "bool"
				case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
					o.Type = "int"
				case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
					o.Type = "float"
				case t.Kind() == reflect.Slice:
					o.Type = "list"
					if f.Tag.Sep == -1 {
						no := false
						o.Sep = &no
					}
				case t.Kind() == reflect.String:
					o.Type = "string"
				default:
					o.Type = t.Kind().String()
				}
				if f.Enum != "" {
					o.Enum = strings.Split(f.Enum, ",")
				}
				if f.Group != nil {
					o.Group = f.Group.Key
				}
				o.Secret = slices.Contains(launcherSecretFlags, f.Name)
				if key, ok := launcherRuntimeFlags[f.Name]; ok {
					o.RuntimeKey, o.Inverted = strings.CutPrefix(key, "!")
				}
				out = append(out, o)
			}
		}
	}
	slices.SortFunc(out, func(a, b launcherOption) int { return strings.Compare(a.Flag, b.Flag) })
	return out
}

var _ = Describe("launcher options", func() {
	It("keeps the generated file of the launcher up to date", func() {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		Expect(enc.Encode(launcherOptions())).To(Succeed())
		if os.Getenv("UPDATE_LAUNCHER_OPTIONS") != "" {
			Expect(os.WriteFile(launcherOptionsFile, buf.Bytes(), 0o600)).To(Succeed())
		}
		have, err := os.ReadFile(launcherOptionsFile)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(have)).To(Equal(buf.String()), "the flags changed: see the comment on launcherOptionsFile")
	})

	It("says for every credential-like flag whether it is a secret", func() {
		looksSecret := regexp.MustCompile(`key|secret|token$|-token|password|seed|jwt|database-url`)
		for _, o := range launcherOptions() {
			if looksSecret.MatchString(o.Flag) && !o.Secret {
				Expect(launcherNotSecretFlags).To(ContainElement(o.Flag), "classify --"+o.Flag)
			}
		}
	})

	It("maps every runtime setting to its flag, or says that no flag sets it", func() {
		flags := map[string]bool{}
		for _, o := range launcherOptions() {
			flags[o.Flag] = true
		}
		mapped := map[string]bool{}
		for flag, key := range launcherRuntimeFlags {
			Expect(flags).To(HaveKey(flag))
			mapped[strings.TrimPrefix(key, "!")] = true
		}
		t := reflect.TypeOf(config.RuntimeSettings{})
		for i := range t.NumField() {
			key, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			if !mapped[key] {
				Expect(launcherNoFlagRuntimeKeys).To(ContainElement(key), "classify the runtime setting "+key)
			}
		}
	})
})
