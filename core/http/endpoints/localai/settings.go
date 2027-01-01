package localai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/studio/hostexec"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/vrambudget"
)

// These keys belong to the add-on owner, not the local runtime settings file
// or the cluster settings. Keep GET filtering and presence-aware POST
// rejection on the same list.
var addonHostSettingsKeys = config.AddonOwnerSettingKeys

// settingsPersisted runs as soon as a save has written the settings file, the
// point from which the config watcher may apply it. Specs replace it to run the
// watcher's step there; it does nothing otherwise.
var settingsPersisted = func(*config.ApplicationConfig) {}

// GetSettingsEndpoint returns current settings with precedence (env > file > defaults)
func GetSettingsEndpoint(app *application.Application) echo.HandlerFunc {
	return func(c echo.Context) error {
		appConfig := app.ApplicationConfig()
		settings := appConfig.ToRuntimeSettings()
		if cs := app.ClusterSettings(); cs != nil {
			// The memory settings are the cluster's: report the stored
			// revision, which a save may send back as memory_revision.
			_, rev := cs.Memory()
			_, settingsRev := cs.Runtime()
			projection, err := settingsProjection(settings)
			if err != nil {
				return err
			}
			projection["memory_scope"] = json.RawMessage(`"cluster"`)
			projection["memory_revision"] = json.RawMessage(strconv.FormatInt(rev, 10))
			// The cluster-wide settings are the cluster's too; a save may
			// send this back as settings_revision.
			projection["settings_scope"] = json.RawMessage(`"cluster"`)
			projection["settings_revision"] = json.RawMessage(strconv.FormatInt(settingsRev, 10))
			if appConfig.Addons.Enabled {
				if err := markAddonOwnerSettings(projection); err != nil {
					return err
				}
			}
			return c.JSON(http.StatusOK, projection)
		}
		if appConfig.Addons.Enabled {
			// Do not expose stale local values as policy, even when the owner is
			// unavailable. Unrelated settings remain readable without an owner RPC.
			// This administrative endpoint already returns RuntimeSettings (including
			// API keys) below. Preserve that authorized contract while removing the
			// owner-only fields; this projection is not a public policy response.
			body, err := json.Marshal(settings) // #nosec G117 -- authenticated administrator settings response; same fields as the non-add-on path.
			if err != nil {
				return err
			}
			var projection map[string]json.RawMessage
			if err := json.Unmarshal(body, &projection); err != nil {
				return err
			}
			if err := markAddonOwnerSettings(projection); err != nil {
				return err
			}
			return c.JSON(http.StatusOK, projection)
		}
		return c.JSON(http.StatusOK, settings)
	}
}

// markAddonOwnerSettings removes the owner's settings from a settings
// projection and tells clients which settings they are.
func markAddonOwnerSettings(projection map[string]json.RawMessage) error {
	for _, key := range addonHostSettingsKeys {
		delete(projection, key)
	}
	keys, err := json.Marshal(addonHostSettingsKeys)
	if err != nil {
		return err
	}
	projection["addon_owner_settings"] = keys
	projection["addon_host_settings_authority"] = json.RawMessage(`"owner_required"`)
	return nil
}

// settingsProjection is settings as a JSON object, for a response that adds
// or removes keys.
func settingsProjection(settings config.RuntimeSettings) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(settings) // #nosec G117 -- authenticated administrator settings response
	if err != nil {
		return nil, err
	}
	var projection map[string]json.RawMessage
	if err := json.Unmarshal(body, &projection); err != nil {
		return nil, err
	}
	return projection, nil
}

// memoryRevision reads the optional memory_revision of a settings body: the
// revision of the cluster memory settings the client read.
func memoryRevision(body []byte) (*int64, error) {
	var probe struct {
		MemoryRevision *int64 `json:"memory_revision"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, err
	}
	return probe.MemoryRevision, nil
}

// settingsRevision reads the optional settings_revision of a settings body:
// the revision of the cluster runtime settings the client read.
func settingsRevision(body []byte) (*int64, error) {
	var probe struct {
		SettingsRevision *int64 `json:"settings_revision"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, err
	}
	return probe.SettingsRevision, nil
}

// stripEnvAPIKeys removes from the posted key list the keys that come from
// the environment or api_keys.json. The UI reads ApiKeys from GET /api/settings, which
// returns the merged env+runtime list, and sends the same list back on Save;
// storing it would duplicate the env keys on every save (#9071) and would
// copy them into the cluster settings of the database.
func stripEnvAPIKeys(settings *config.RuntimeSettings, envKeys []string) {
	if settings.ApiKeys == nil {
		return
	}
	runtimeOnly := make([]string, 0, len(*settings.ApiKeys))
	for _, k := range *settings.ApiKeys {
		if !slices.Contains(envKeys, k) {
			runtimeOnly = append(runtimeOnly, k)
		}
	}
	settings.ApiKeys = &runtimeOnly
}

// UpdateSettingsEndpoint updates settings, saves to file, and applies immediately
func UpdateSettingsEndpoint(app *application.Application) echo.HandlerFunc {
	return func(c echo.Context) error {
		appConfig := app.ApplicationConfig()
		startupConfig := app.StartupConfig()

		if startupConfig == nil {
			startupConfig = appConfig
		}

		body, err := io.ReadAll(c.Request().Body)
		if err != nil {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Failed to read request body: " + err.Error(),
			})
		}

		if appConfig.Addons.Enabled {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false, Error: "Failed to parse JSON: " + err.Error(),
				})
			}
			// Check presence before typed decoding: null and even invalid typed
			// values must reject the entire patch before any local side effects.
			// EqualFold matches encoding/json's case-insensitive tagged names.
			for field := range fields {
				for _, key := range addonHostSettingsKeys {
					if strings.EqualFold(field, key) {
						return c.JSON(http.StatusConflict, schema.SettingsResponse{
							Success: false, Error: key + " is set on the add-on owner, not through /api/settings",
						})
					}
				}
			}
		}

		var settings config.RuntimeSettings
		if err := json.Unmarshal(body, &settings); err != nil {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Failed to parse JSON: " + err.Error(),
			})
		}
		config.MapRemovedRuntimeSettings(body, &settings)

		// The ports and the SearXNG address of the chats' web tools.
		if settings.ChatsWebPorts != nil {
			if _, err := config.ParsePorts(*settings.ChatsWebPorts); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid chats_web_ports: " + err.Error(),
				})
			}
		}
		if settings.ChatsWebSearXNGURL != nil {
			if err := config.ValidateSearXNGURL(*settings.ChatsWebSearXNGURL); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid chats_web_searxng_url: " + err.Error(),
				})
			}
		}

		if settings.ChatsWebSearchProviders != nil {
			if _, err := config.ParseSearchProviders(*settings.ChatsWebSearchProviders, true); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid chats_web_search_providers: " + err.Error(),
				})
			}
		}

		// The network of the Sandbox commands.
		if msg := validateEgressSettings(settings, body, appConfig.ChatsEgressAllowPrivate); msg != "" {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: msg})
		}

		// Validate timeouts if provided
		if settings.WatchdogIdleTimeout != nil {
			if _, err := time.ParseDuration(*settings.WatchdogIdleTimeout); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid watchdog_idle_timeout format: " + err.Error(),
				})
			}
		}
		if settings.WatchdogBusyTimeout != nil {
			if _, err := time.ParseDuration(*settings.WatchdogBusyTimeout); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid watchdog_busy_timeout format: " + err.Error(),
				})
			}
		}
		if settings.WatchdogInterval != nil {
			if _, err := time.ParseDuration(*settings.WatchdogInterval); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid watchdog_interval format: " + err.Error(),
				})
			}
		}
		if settings.LRUEvictionRetryInterval != nil {
			if _, err := time.ParseDuration(*settings.LRUEvictionRetryInterval); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid lru_eviction_retry_interval format: " + err.Error(),
				})
			}
		}
		if settings.OpenResponsesStoreTTL != nil {
			if *settings.OpenResponsesStoreTTL != "0" && *settings.OpenResponsesStoreTTL != "" {
				if _, err := time.ParseDuration(*settings.OpenResponsesStoreTTL); err != nil {
					return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
						Success: false,
						Error:   "Invalid open_responses_store_ttl format: " + err.Error(),
					})
				}
			}
		}

		// Reject a malformed VRAM budget up front so a bad value never reaches
		// the config (ApplyRuntimeSettings is fail-open and would silently skip
		// installing the cap). An empty string is allowed: it clears the cap.
		if settings.VRAMBudget != nil && *settings.VRAMBudget != "" {
			if _, err := vrambudget.Parse(*settings.VRAMBudget); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
					Success: false,
					Error:   "Invalid vram_budget format: " + err.Error(),
				})
			}
		}

		// The built-in chat tools: a mode the chats understand, and pins only for
		// tools and skills an add-on may replace.
		if settings.ChatsHostExec != nil && !hostexec.ValidMode(*settings.ChatsHostExec) {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Invalid chats_host_exec: use off, ask or on",
			})
		}
		if v := settings.ChatsToolBudgetPercent; v != nil && !config.ValidToolBudgetPercent(*v) {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Invalid chats_tool_budget_percent: use 0 to disable or a percentage from 1 to 100",
			})
		}
		if settings.ChatsToolSearch != nil && !config.ValidToolSearch(strings.ToLower(strings.TrimSpace(*settings.ChatsToolSearch))) {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Invalid chats_tool_search: use auto, on or off",
			})
		}
		if settings.Incognito != nil && !config.ValidIncognito(*settings.Incognito) {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Invalid incognito: use allow or forbid",
			})
		}
		if settings.IncognitoMaxLevel != nil && !config.ValidIncognitoMaxLevel(*settings.IncognitoMaxLevel) {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "Invalid incognito_max_level: use memory-off or zero-retention",
			})
		}
		if settings.ChatsToolProviders != nil {
			for tool, addon := range *settings.ChatsToolProviders {
				if !(contract.Replaceable(tool) || contract.ReplaceableSkill(tool)) || !validAddonID(addon) {
					return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
						Success: false,
						Error:   "Invalid chats_tool_providers: map a replaceable tool (bash, web_search, web_fetch) or skill (xlsx, docx, pptx, pdf) to an add-on ID",
					})
				}
			}
		}

		// The owner's value is the deployment's value. A frontend reads it from
		// the owner at every refresh, so a change made here would be undone and
		// would not reach the other frontends.
		if app.AddonFrontend() && settings.OfficialLibraries != nil && *settings.OfficialLibraries != appConfig.OfficialLibraries {
			return c.JSON(http.StatusConflict, schema.SettingsResponse{
				Success: false,
				Error:   "official_libraries is set on the add-on owner, not on a frontend",
			})
		}

		if msg := validateP2PSettings(app, settings); msg != "" {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: msg})
		}

		if settings.LocalInference != nil {
			if err := config.ValidateLocalInference(*settings.LocalInference); err != nil {
				return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: err.Error()})
			}
		}

		if err := config.ValidateReclaimSettings(settings); err != nil {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: "Invalid storage reclaim setting: " + err.Error()})
		}

		stripEnvAPIKeys(&settings, appConfig.FixedAPIKeys(startupConfig.ApiKeys))

		// In distributed mode the memory settings and the other cluster-wide
		// settings (config.ClusterSettingKeys) are stored once for the
		// cluster and applied on every frontend, this one included, by the
		// cluster settings service; they never reach this frontend's file.
		var memoryRev, settingsRev int64
		if app.ClusterSettingsPending() {
			// The database was not reachable at start: a cluster setting
			// saved to this frontend's file would apply here only.
			memory, rest := config.SplitMemorySettings(settings)
			if cluster, _ := config.SplitClusterSettings(rest); !memory.IsEmpty() || !cluster.IsEmpty() {
				return c.JSON(http.StatusServiceUnavailable, schema.SettingsResponse{
					Success: false, Error: application.ErrClusterSettingsUnavailable.Error(),
				})
			}
		}
		if cs := app.ClusterSettings(); cs != nil {
			memory, rest := config.SplitMemorySettings(settings)
			cluster, local := config.SplitClusterSettings(rest)
			var memoryExpected, settingsExpected *int64
			if !memory.IsEmpty() {
				if memoryExpected, err = memoryRevision(body); err != nil {
					return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: "Invalid memory_revision: " + err.Error()})
				}
			}
			if !cluster.IsEmpty() {
				if settingsExpected, err = settingsRevision(body); err != nil {
					return c.JSON(http.StatusBadRequest, schema.SettingsResponse{Success: false, Error: "Invalid settings_revision: " + err.Error()})
				}
			}
			if err := app.CheckPromptCacheCluster(c.Request().Context(), memory); err != nil {
				return c.JSON(http.StatusConflict, schema.SettingsResponse{Success: false, Error: err.Error()})
			}
			if !memory.IsEmpty() || !cluster.IsEmpty() {
				// Both documents in one save: a stale revision refuses the
				// whole save, so it never stores half of it.
				mRev, sRev, err := cs.UpdateDocuments(c.Request().Context(), memory, memoryExpected, cluster, settingsExpected, actor(c))
				if errors.Is(err, clustersettings.ErrStaleRevision) {
					return c.JSON(http.StatusConflict, schema.SettingsResponse{
						Success:          false,
						Error:            "The settings were changed by someone else. Reload the settings and apply again.",
						MemoryRevision:   mRev,
						SettingsRevision: sRev,
					})
				}
				if err != nil {
					return c.JSON(http.StatusInternalServerError, schema.SettingsResponse{Success: false, Error: "Failed to store the cluster settings: " + err.Error()})
				}
				if !memory.IsEmpty() {
					memoryRev = mRev
				}
				if !cluster.IsEmpty() {
					settingsRev = sRev
				}
			}
			settings = local
			if local.IsEmpty() {
				return c.JSON(http.StatusOK, schema.SettingsResponse{Success: true, Message: "Settings updated successfully", MemoryRevision: memoryRev, SettingsRevision: settingsRev})
			}
		}

		// Save to file
		if appConfig.DynamicConfigsDir == "" {
			return c.JSON(http.StatusBadRequest, schema.SettingsResponse{
				Success: false,
				Error:   "DynamicConfigsDir is not set",
			})
		}

		// Read whatever is already persisted: it is both the source of truth
		// for branding asset filenames (below) and the base we merge this
		// request onto before writing. A read failure must not let a Save
		// silently discard the existing settings — surface it instead.
		persisted, err := appConfig.ReadPersistedSettings()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, schema.SettingsResponse{
				Success: false,
				Error:   "Failed to read existing settings: " + err.Error(),
			})
		}

		// Branding asset filenames are owned exclusively by
		// /api/branding/asset/{kind} (upload/delete). The Settings page also
		// round-trips them via GET /api/settings, but its local state is stale
		// once an asset has been uploaded — clicking Save would otherwise
		// clobber the uploaded basename with the empty string the UI loaded
		// at page open. Replace whatever the body sent for these three fields
		// with the values currently on disk so /api/settings can never
		// regress them.
		settings.LogoFile = persisted.LogoFile
		settings.LogoHorizontalFile = persisted.LogoHorizontalFile
		settings.FaviconFile = persisted.FaviconFile

		// Persist as a partial update: overlay only the fields this request set
		// onto the settings already on disk. Focused admin pages POST just the
		// keys they own (the Middleware proxy tab sends only mitm_listen; the
		// detector table only pii_default_detectors), so writing the request
		// body verbatim would null every unrelated setting (the no-omitempty
		// api_keys / pii_default_detectors fields even round-trip as JSON
		// null). The full Settings page still round-trips every field, so its
		// Save is unchanged.
		toPersist := persisted
		toPersist.MergeNonNil(settings)

		// Snapshot what the side effects compare against before the file is
		// written. The config watcher applies the new file to appConfig on
		// its own goroutine, so a later snapshot can already hold the new
		// values and hide the change.
		base := app.CaptureLiveSettingsBaseline()
		if err := appConfig.WritePersistedSettings(toPersist); err != nil {
			return c.JSON(http.StatusInternalServerError, schema.SettingsResponse{
				Success: false,
				Error:   "Failed to write settings file: " + err.Error(),
			})
		}
		settingsPersisted(appConfig)

		restartRequired, err := app.ApplyLiveSettings(settings, base)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, schema.SettingsResponse{
				Success: false,
				Error:   "Settings saved but " + err.Error(),
			})
		}

		return c.JSON(http.StatusOK, schema.SettingsResponse{
			Success:          true,
			Message:          "Settings updated successfully",
			RestartRequired:  restartRequired,
			MemoryRevision:   memoryRev,
			SettingsRevision: settingsRev,
		})
	}
}

// validateP2PSettings checks the P2P settings of a request and returns the
// error to show, or "".
func validateP2PSettings(app *application.Application, s config.RuntimeSettings) string {
	if s.P2PMode != nil {
		if err := config.ValidateP2PMode(*s.P2PMode); err != nil {
			return "Invalid p2p_mode: " + err.Error()
		}
		if err := app.CheckP2PMode(*s.P2PMode); err != nil {
			return err.Error()
		}
	}
	if s.P2PRelayMode != nil {
		if err := config.ValidateP2PRelayMode(*s.P2PRelayMode); err != nil {
			return "Invalid p2p_relay_mode: " + err.Error()
		}
	}
	if s.P2PBootstrapPeers != nil {
		if err := config.ValidateP2PPeerAddrs(*s.P2PBootstrapPeers); err != nil {
			return "Invalid p2p_bootstrap_peers: " + err.Error()
		}
	}
	if s.P2PRelays != nil {
		if err := config.ValidateP2PRelays(*s.P2PRelays); err != nil {
			return "Invalid p2p_relays: " + err.Error()
		}
	}
	if s.P2PRelayRateLimit != nil && *s.P2PRelayRateLimit < 0 {
		return "Invalid p2p_relay_rate_limit: use 0 (no limit) or a number of bytes per second"
	}
	return ""
}

var addonIDShape = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func validAddonID(id string) bool { return addonIDShape.MatchString(id) }

// validateEgressSettings checks the chats_egress_* settings of a request and
// returns the error to show, or "". Turning chats_egress_allow_private on
// needs chats_egress_private_confirm with the typed phrase in the same body;
// the phrase is a person's act, it is not stored.
func validateEgressSettings(s config.RuntimeSettings, body []byte, privateOn bool) string {
	for name, v := range map[string]*string{"chats_egress_ceiling": s.ChatsEgressCeiling, "chats_egress_default": s.ChatsEgressDefault} {
		if v != nil && !config.ValidEgressPreset(*v) {
			return "Invalid " + name + ": use off, registries or all"
		}
	}
	if s.ChatsEgressPorts != nil {
		if _, err := config.ParseEgressPorts(*s.ChatsEgressPorts); err != nil {
			return "Invalid chats_egress_ports: " + err.Error()
		}
	}
	if s.ChatsEgressExtraRegistries != nil {
		if _, err := config.ParseEgressHosts(*s.ChatsEgressExtraRegistries); err != nil {
			return "Invalid chats_egress_extra_registries: " + err.Error()
		}
	}
	if s.ChatsEgressAllowedHosts != nil {
		// An IP literal is judged with the private switch as this request
		// leaves it.
		priv := privateOn
		if s.ChatsEgressAllowPrivate != nil {
			priv = *s.ChatsEgressAllowPrivate
		}
		if _, err := config.ParseEgressAllowedHosts(*s.ChatsEgressAllowedHosts, priv); err != nil {
			return "Invalid chats_egress_allowed_hosts: " + err.Error()
		}
	}
	if s.ChatsEgressAuditDays != nil && (*s.ChatsEgressAuditDays < 1 || *s.ChatsEgressAuditDays > 365) {
		return "Invalid chats_egress_audit_days: use 1 to 365"
	}
	for name, v := range map[string]*int{
		"worker_history_retention_days":       s.WorkerHistoryRetentionDays,
		"worker_history_daily_retention_days": s.WorkerHistoryDailyRetentionDays,
	} {
		if v != nil && (*v < 1 || *v > config.MaxWorkerHistoryDays) {
			return fmt.Sprintf("Invalid %s: use 1 to %d", name, config.MaxWorkerHistoryDays)
		}
	}
	if v := s.BackendLogsMaxSizeMB; v != nil && (*v < 1 || *v > config.MaxBackendLogsSizeMB) {
		return fmt.Sprintf("Invalid backend_logs_max_size_mb: use 1 to %d", config.MaxBackendLogsSizeMB)
	}
	if v := s.BackendLogsRetentionDays; v != nil && (*v < 1 || *v > config.MaxBackendLogsRetentionDays) {
		return fmt.Sprintf("Invalid backend_logs_retention_days: use 1 to %d", config.MaxBackendLogsRetentionDays)
	}
	if s.ChatsIndexMaxTextBytes != nil && (*s.ChatsIndexMaxTextBytes < config.MinChatsIndexMaxTextBytes || *s.ChatsIndexMaxTextBytes > config.MaxChatsIndexMaxTextBytes) {
		return fmt.Sprintf("Invalid chats_index_max_text_bytes: use %d to %d", config.MinChatsIndexMaxTextBytes, config.MaxChatsIndexMaxTextBytes)
	}
	if s.BlobCacheSizeMiB != nil && *s.BlobCacheSizeMiB < -1 {
		return "Invalid blob_cache_size_mib: use -1 (off), 0 (automatic) or a size in MiB"
	}
	if s.PluginsHookTimeoutSeconds != nil && (*s.PluginsHookTimeoutSeconds < 1 || *s.PluginsHookTimeoutSeconds > config.MaxPluginHookTimeoutSeconds) {
		return fmt.Sprintf("Invalid plugins_hook_timeout_seconds: use 1 to %d", config.MaxPluginHookTimeoutSeconds)
	}
	if s.PluginsMaxBytes != nil && (*s.PluginsMaxBytes < config.MinPluginMaxBytes || *s.PluginsMaxBytes > config.MaxPluginMaxBytes) {
		return fmt.Sprintf("Invalid plugins_max_bytes: use %d to %d", config.MinPluginMaxBytes, config.MaxPluginMaxBytes)
	}
	if s.PluginsModelTiers != nil {
		for k, v := range *s.PluginsModelTiers {
			if !slices.Contains(config.PluginModelTierNames, k) || strings.TrimSpace(v) == "" {
				return "Invalid plugins_model_tiers: the keys are haiku, sonnet and opus, each with a model"
			}
		}
	}
	if s.ChatsExtractMaxBytes != nil && (*s.ChatsExtractMaxBytes < config.MinChatsExtractMaxBytes || *s.ChatsExtractMaxBytes > config.MaxChatsExtractMaxBytes) {
		return fmt.Sprintf("Invalid chats_extract_max_bytes: use %d to %d", config.MinChatsExtractMaxBytes, config.MaxChatsExtractMaxBytes)
	}
	if s.ChatsExtractMaxEntries != nil && (*s.ChatsExtractMaxEntries < config.MinChatsExtractMaxEntries || *s.ChatsExtractMaxEntries > config.MaxChatsExtractMaxEntries) {
		return fmt.Sprintf("Invalid chats_extract_max_entries: use %d to %d", config.MinChatsExtractMaxEntries, config.MaxChatsExtractMaxEntries)
	}
	if s.ChatsAddonToolLimit != nil && (*s.ChatsAddonToolLimit < config.MinChatsAddonToolLimit || *s.ChatsAddonToolLimit > config.MaxChatsAddonToolLimit) {
		return fmt.Sprintf("Invalid chats_addon_tool_limit: use %d to %d", config.MinChatsAddonToolLimit, config.MaxChatsAddonToolLimit)
	}
	if s.ChatsMaxIterations != nil && (*s.ChatsMaxIterations < 1 || *s.ChatsMaxIterations > config.MaxChatsMaxIterations) {
		return fmt.Sprintf("Invalid chats_max_iterations: use 1 to %d", config.MaxChatsMaxIterations)
	}
	if s.ChatsGoalMaxTurns != nil && (*s.ChatsGoalMaxTurns < 1 || *s.ChatsGoalMaxTurns > config.MaxChatsGoalMaxTurns) {
		return fmt.Sprintf("Invalid chats_goal_max_turns: use 1 to %d", config.MaxChatsGoalMaxTurns)
	}
	if s.ChatsGoalMaxSteps != nil && (*s.ChatsGoalMaxSteps < 1 || *s.ChatsGoalMaxSteps > config.MaxChatsGoalMaxSteps) {
		return fmt.Sprintf("Invalid chats_goal_max_steps: use 1 to %d", config.MaxChatsGoalMaxSteps)
	}
	if s.ChatsLoopMinInterval != nil {
		d, err := time.ParseDuration(strings.TrimSpace(*s.ChatsLoopMinInterval))
		if err != nil || d < config.MinChatsLoopInterval || d > config.MaxChatsLoopInterval {
			return "Invalid chats_loop_min_interval: use a duration from 30s to 24h, such as 1m"
		}
	}
	if s.ChatsTriggerRunLimit != nil {
		d, err := time.ParseDuration(strings.TrimSpace(*s.ChatsTriggerRunLimit))
		if err != nil || d < config.MinChatsTriggerRunLimit || d > config.MaxChatsTriggerRunLimit {
			return "Invalid chats_trigger_run_limit: use a duration from 1m to 24h, such as 15m"
		}
	}
	for _, c := range []struct {
		name string
		v    *int
		hi   int
	}{
		{"chats_trigger_max_per_user", s.ChatsTriggerMaxPerUser, config.MaxChatsTriggerMaxPerUser},
		{"chats_trigger_max_daily_cap", s.ChatsTriggerMaxDailyCap, config.MaxChatsTriggerMaxDailyCap},
		{"chats_addon_runs_per_hour", s.ChatsAddonRunsPerHour, config.MaxChatsAddonRunsPerHour},
		{"chats_addon_runs_at_once", s.ChatsAddonRunsAtOnce, config.MaxChatsAddonRunsAtOnce},
		{"chats_agent_runs_at_once", s.ChatsAgentRunsAtOnce, config.MaxChatsAgentRunsAtOnce},
		{"chats_addon_tool_calls_per_hour", s.ChatsAddonToolCallsPerHour, config.MaxChatsAddonToolCallsPerHour},
		{"chats_addon_tool_calls_at_once", s.ChatsAddonToolCallsAtOnce, config.MaxChatsAddonToolCallsAtOnce},
		{"chats_mcp_result_max_files", s.ChatsMCPResultMaxFiles, config.MaxChatsMCPResultMaxFiles},
		{"chats_mcp_result_max_mb", s.ChatsMCPResultMaxMB, config.MaxChatsMCPResultMaxMB},
		{"chats_mcp_result_total_mb", s.ChatsMCPResultTotalMB, config.MaxChatsMCPResultTotalMB},
		{"chats_loop_max_runs", s.ChatsLoopMaxRuns, config.MaxChatsLoopMaxRuns},
		{"chats_loop_max_per_chat", s.ChatsLoopMaxPerChat, config.MaxChatsLoopMaxPerChat},
		{"chats_loop_max_per_user", s.ChatsLoopMaxPerUser, config.MaxChatsLoopMaxPerUser},
		{"chats_loop_daily_runs", s.ChatsLoopDailyRuns, config.MaxChatsLoopDailyRuns},
		{"chats_loop_daily_script_checks", s.ChatsLoopDailyScriptChecks, config.MaxChatsLoopDailyScriptChecks},
	} {
		if c.v != nil && (*c.v < 1 || *c.v > c.hi) {
			return fmt.Sprintf("Invalid %s: use 1 to %d", c.name, c.hi)
		}
	}
	if s.ChatsEgressAllowPrivate != nil && *s.ChatsEgressAllowPrivate && !privateOn {
		var confirm struct {
			Phrase string `json:"chats_egress_private_confirm"`
		}
		_ = json.Unmarshal(body, &confirm)
		if strings.TrimSpace(confirm.Phrase) != config.EgressPrivatePhrase {
			return "Turning chats_egress_allow_private on needs chats_egress_private_confirm: \"" + config.EgressPrivatePhrase + "\""
		}
	}
	return ""
}
