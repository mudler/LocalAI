// SPDX-License-Identifier: MIT
package cli

import (
	"os"
	"strings"
)

// explicitSecuritySetting is a security runtime setting (see
// config.SecuritySettingKeys) that a flag or an environment variable of
// local-ai run sets.
type explicitSecuritySetting struct {
	key  string   // the runtime setting, by JSON name
	flag string   // the flag, without the leading dashes
	envs []string // the environment variables of the flag
}

// explicitSecuritySettings lists the flags of the security settings. In
// distributed mode a security value set here is a floor the cluster
// settings cannot lower on this frontend; a value equal to the default
// (LOCALAI_P2P_MODE=off, LOCALAI_DISABLE_CSRF=false) is a floor too, so the
// flag must be known as set even when its value cannot show it.
var explicitSecuritySettings = []explicitSecuritySetting{
	{"cors", "cors", []string{"LOCALAI_CORS", "CORS"}},
	{"csrf", "disable-csrf", []string{"LOCALAI_DISABLE_CSRF"}},
	{"p2p_mode", "p2p-mode", []string{"LOCALAI_P2P_MODE"}},
	{"chats_host_exec", "chats-host-exec", []string{"LOCALAI_CHATS_HOST_EXEC"}},
	{"mcp_stdio", "mcp-stdio", []string{"LOCALAI_MCP_STDIO"}},
	{"automations_skip_approvals", "automations-skip-approvals", []string{"LOCALAI_AUTOMATIONS_SKIP_APPROVALS"}},
	{"shared_pages_enabled", "disable-shared-pages", []string{"LOCALAI_DISABLE_SHARED_PAGES"}},
	{"user_page_shares_enabled", "disable-user-page-shares", []string{"LOCALAI_DISABLE_USER_PAGE_SHARES"}},
	{"chats_localai_admin", "disable-local-ai-assistant", []string{"LOCALAI_DISABLE_ASSISTANT"}},
}

// securitySettingsWithoutFlag are the security settings that no flag or
// variable of local-ai run sets, with the reason; with the table above they
// cover config.SecuritySettingKeys.
var securitySettingsWithoutFlag = map[string]string{
	"api_keys":                     "the keys of --api-keys are a source of their own, merged with the cluster's keys",
	"chats_egress_ceiling":         "set in Settings or on the add-on owner only",
	"chats_egress_default":         "set in Settings or on the add-on owner only",
	"chats_egress_allow_private":   "set in Settings or on the add-on owner only",
	"chats_web_allow_private":      "set in Settings only",
	"mcp_connectors_allow_private": "set in Settings only",
	"client_jobs_allow_all_tools":  "set in Settings only",
	"chat_trace_capture":           "set in Settings only",
	"plugins_user_installs":        "set in Settings only",
	"p2p_public_dht":               "set in Settings only",
}

// explicitRuntimeSettings returns the security settings that args (the
// command line after the program name) or the environment set.
func explicitRuntimeSettings(args []string, lookupEnv func(string) (string, bool)) []string {
	var out []string
	for _, s := range explicitSecuritySettings {
		if flagGiven(args, s.flag) || envGiven(lookupEnv, s.envs) {
			out = append(out, s.key)
		}
	}
	return out
}

func flagGiven(args []string, name string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--"+name || strings.HasPrefix(a, "--"+name+"=") || a == "--no-"+name {
			return true
		}
	}
	return false
}

func envGiven(lookupEnv func(string) (string, bool), names []string) bool {
	for _, n := range names {
		if _, ok := lookupEnv(n); ok {
			return true
		}
	}
	return false
}

// osExplicitRuntimeSettings is explicitRuntimeSettings for this process.
func osExplicitRuntimeSettings() []string {
	return explicitRuntimeSettings(os.Args[1:], os.LookupEnv)
}
