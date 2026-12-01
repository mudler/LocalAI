package auth

// RouteFeature maps a route pattern + HTTP method to a required feature.
type RouteFeature struct {
	Method  string // "POST", "GET", "*" (any)
	Pattern string // Echo route pattern, e.g. "/v1/chat/completions"
	Feature string // Feature constant, e.g. FeatureChat
}

// RouteFeatureRegistry is the single source of truth for endpoint -> feature mappings.
// To gate a new endpoint, add an entry here -- no other file changes needed.
//
// A route may appear in more than one row: one row with a user feature, and one
// row with a client feature. A user passes the row of its feature, and a client
// key passes the row of a feature in its allow-list. A route with no client row
// is refused to every client key.
var RouteFeatureRegistry = []RouteFeature{
	// Client routes: the only routes a client key can reach, each under one
	// client feature of the key's allow-list. A route missing here is refused
	// to every client key (see the spec "has every client route classified and every client key
	// route registered" in core/http/routes).
	{"GET", "/api/client/self", FeatureClientSelf},
	{"GET", "/api/client/addons/:addon/*", FeatureClientAddons},
	{"POST", "/api/client/addons/:addon/*", FeatureClientAddons},
	{"PUT", "/api/client/addons/:addon/*", FeatureClientAddons},
	{"PATCH", "/api/client/addons/:addon/*", FeatureClientAddons},
	{"DELETE", "/api/client/addons/:addon/*", FeatureClientAddons},
	// The inference routes of a paired client (client_inference). This list is
	// frozen by the spec "freezes the routes of client_inference" in
	// features_client_test.go: add a route here only on purpose, since every key
	// that holds the feature gets it. These rows do not gate users: each route
	// keeps its user row above or below (GET /v1/models has none).
	{"POST", "/v1/chat/completions", FeatureClientInference},
	{"POST", "/v1/audio/transcriptions", FeatureClientInference},
	{"POST", "/tts", FeatureClientInference},
	{"POST", "/v1/audio/speech", FeatureClientInference},
	{"POST", "/v1/audio/classification", FeatureClientInference},
	{"GET", "/v1/realtime", FeatureClientInference},
	{"GET", "/v1/models", FeatureClientInference},
	// A user pairs their own devices over P2P. These are the only P2P routes
	// that are not for administrators. No client row: a client key is refused.
	{"GET", "/api/p2p/me", FeatureP2PPair},
	{"POST", "/api/p2p/me/invites", FeatureP2PPair},
	{"GET", "/api/p2p/me/invites", FeatureP2PPair},
	{"DELETE", "/api/p2p/me/invites/:id", FeatureP2PPair},
	{"GET", "/api/p2p/me/devices", FeatureP2PPair},
	{"PATCH", "/api/p2p/me/devices/:id", FeatureP2PPair},
	{"DELETE", "/api/p2p/me/devices/:id", FeatureP2PPair},
	{"POST", "/api/chats", FeatureChats},
	{"GET", "/api/chats", FeatureChats},
	{"GET", "/api/chats/:id", FeatureChats},
	{"DELETE", "/api/chats/:id", FeatureChats},
	{"PATCH", "/api/chats/:id", FeatureChats},
	{"GET", "/api/chats/search", FeatureChats},
	{"POST", "/api/chats/import", FeatureChats},
	{"POST", "/api/chats/:id/regenerate", FeatureChats},
	{"POST", "/api/chats/:id/resume", FeatureChats},
	{"POST", "/api/chats/:id/messages/:seq/edit", FeatureChats},
	{"POST", "/api/chats/:id/fork", FeatureChats},
	{"GET", "/api/chats/:id/export", FeatureChats},
	{"GET", "/api/chats/:id/files", FeatureChats},
	{"GET", "/api/chats/:id/output/:file/:name", FeatureChats},
	{"GET", "/api/chats/:id/agents", FeatureChats},
	{"GET", "/api/chats/:id/agents/:agent_id/messages", FeatureChats},
	{"POST", "/api/chats/:id/agents/:agent_id/stop", FeatureChats},
	{"GET", "/api/chats/:id/messages", FeatureChats},
	{"POST", "/api/chats/:id/messages", FeatureChats},
	{"GET", "/api/chats/:id/goal", FeatureChats},
	{"PUT", "/api/chats/:id/goal", FeatureChats},
	{"DELETE", "/api/chats/:id/goal", FeatureChats},
	{"GET", "/api/chats/:id/dock", FeatureChats},
	{"PUT", "/api/chats/:id/dock", FeatureChats},
	{"POST", "/api/chats/:id/goal/resume", FeatureChats},
	{"PATCH", "/api/chats/:id/pending/:pid", FeatureChats},
	{"DELETE", "/api/chats/:id/pending/:pid", FeatureChats},
	{"POST", "/api/chats/:id/send-now", FeatureChats},
	{"POST", "/api/chats/:id/compact", FeatureChats},
	{"POST", "/api/chats/:id/clear", FeatureChats},
	{"POST", "/api/chats/:id/stop", FeatureChats},
	{"GET", "/api/chats/:id/events", FeatureChats},
	{"GET", "/api/chats/:id/loops", FeatureChats},
	{"POST", "/api/chats/:id/loops", FeatureChats},
	{"DELETE", "/api/chats/:id/loops", FeatureChats},
	{"PUT", "/api/chats/:id/loops/:loopId", FeatureChats},
	{"DELETE", "/api/chats/:id/loops/:loopId", FeatureChats},
	{"POST", "/api/chats/:id/jobs/:job/kill", FeatureChats},
	{"GET", "/api/chats/files", FeatureChats},
	{"DELETE", "/api/chats/files", FeatureChats},
	{"GET", "/api/chats/files/content", FeatureChats},
	{"GET", "/api/chats/files/preview", FeatureChats},
	{"PUT", "/api/chats/files/content", FeatureChats},
	{"POST", "/api/chats/files/folders", FeatureChats},
	{"POST", "/api/chats/files/move", FeatureChats},
	{"GET", "/api/chats/files/trash", FeatureChats},
	{"DELETE", "/api/chats/files/trash", FeatureChats},
	{"DELETE", "/api/chats/files/trash/:rev", FeatureChats},
	{"POST", "/api/chats/files/extract", FeatureChats},
	{"POST", "/api/chats/files/undo", FeatureChats},
	{"GET", "/api/chats/files/history", FeatureChats},
	{"GET", "/api/chats/files/shares", FeatureChats},
	{"POST", "/api/chats/files/shares", FeatureChats},
	{"GET", "/api/chats/files/shares/:id/grants", FeatureChats},
	{"PUT", "/api/chats/files/shares/:id/grants/:principal", FeatureChats},
	{"DELETE", "/api/chats/files/shares/:id/grants/:principal", FeatureChats},
	{"GET", "/api/chats/files/shares/:id/users", FeatureChats},
	{"GET", "/api/chats/files/search", FeatureChats},
	{"GET", "/api/workspace/events", FeatureChats},
	{"GET", "/api/chats/wellknown/:name", FeatureChats},
	{"PUT", "/api/chats/wellknown/:name", FeatureChats},
	{"POST", "/api/chats/wellknown/:name/revert", FeatureChats},
	{"GET", "/api/chats/wellknown/:name/schema", FeatureChats},
	{"GET", "/api/chats/wellknown/:name/versions", FeatureChats},
	{"GET", "/api/chats/skills", FeatureChats},
	{"POST", "/api/chats/skills", FeatureChats},
	{"POST", "/api/chats/skills/import", FeatureChats},
	{"GET", "/api/chats/skills/personal/:name/export", FeatureChats},
	{"GET", "/api/chats/skills/:layer/:name", FeatureChats},
	{"PUT", "/api/chats/skills/:layer/:name", FeatureChats},
	{"DELETE", "/api/chats/skills/:layer/:name", FeatureChats},
	{"PUT", "/api/chats/:id/skills", FeatureChats},
	{"GET", "/api/chats/projects", FeatureChats},
	{"POST", "/api/chats/projects", FeatureChats},
	{"GET", "/api/chats/projects/shared", FeatureChats},
	{"GET", "/api/chats/projects/shared/:ref", FeatureChats},
	{"GET", "/api/chats/projects/shared/:ref/memory", FeatureChats},
	{"GET", "/api/chats/projects/:id", FeatureChats},
	{"PATCH", "/api/chats/projects/:id", FeatureChats},
	{"DELETE", "/api/chats/projects/:id", FeatureChats},
	{"POST", "/api/chats/projects/:id/archive", FeatureChats},
	{"POST", "/api/chats/projects/:id/restore", FeatureChats},
	{"GET", "/api/chats/projects/:id/memory", FeatureChats},
	{"PUT", "/api/chats/projects/:id/memory/:file", FeatureChats},
	{"GET", "/api/chats/projects/:id/chats", FeatureChats},
	// The three lists show objects of another feature, so they need that
	// feature; the handlers also check the chats feature, which the project
	// page itself needs.
	{"GET", "/api/chats/projects/:id/agents", FeatureAgents},
	{"GET", "/api/chats/projects/:id/connections", FeatureConnectors},
	{"GET", "/api/chats/projects/:id/triggers", FeatureTriggers},
	{"GET", "/api/chats/projects/:id/loops", FeatureChats},
	{"PUT", "/api/chats/:id/project", FeatureChats},
	{"PUT", "/api/chats/:id/projects", FeatureChats},
	{"GET", "/api/chats/draft/tools", FeatureChats},
	{"GET", "/api/chats/draft/addons", FeatureChats},
	{"GET", "/api/chats/draft/egress", FeatureChats},
	{"GET", "/api/chats/draft/reach", FeatureChats},
	{"GET", "/api/chats/:id/addons", FeatureChats},
	{"PUT", "/api/chats/:id/addons", FeatureChats},
	// The plugin switches of a chat are part of the chat; the route also
	// needs the plugins feature (routes/plugins.go).
	{"PUT", "/api/chats/:id/plugins", FeatureChats},
	{"PUT", "/api/chats/:id/connections", FeatureChats},
	{"PUT", "/api/chats/:id/builtins", FeatureChats},
	{"POST", "/api/chats/:id/host-exec/consent", FeatureChats},
	{"GET", "/api/chats/sandbox-profiles", FeatureChats},
	{"GET", "/api/chats/:id/sandbox-profile", FeatureChats},
	{"PUT", "/api/chats/:id/sandbox-profile", FeatureChats},
	{"GET", "/api/chats/:id/egress", FeatureChats},
	{"GET", "/api/chats/:id/reach", FeatureChats},
	{"PUT", "/api/chats/:id/egress", FeatureChats},
	{"DELETE", "/api/chats/:id/egress/rules/:host/:port", FeatureChats},
	{"POST", "/api/chats/:id/egress/consent", FeatureChats},
	{"GET", "/api/chats/notifications", FeatureChats},
	{"DELETE", "/api/chats/notifications", FeatureChats},
	{"GET", "/api/chats/notifications/count", FeatureChats},
	{"GET", "/api/chats/conversion", FeatureChats},
	{"POST", "/api/chats/import/browser", FeatureChats},
	{"POST", "/api/chats/notifications/read", FeatureChats},
	{"GET", "/api/chats/notifications/events", FeatureChats},
	// The pages need the pages feature as well; the handlers check it, so the
	// permissions this entry loads are reused without another query.
	{"GET", "/api/chats/pages", FeatureChats},
	{"GET", "/api/chats/pages/:name", FeatureChats},
	{"GET", "/api/chats/pages/:name/files", FeatureChats},
	{"GET", "/api/chats/pages/:name/file", FeatureChats},
	{"PUT", "/api/chats/pages/:name/file", FeatureChats},
	{"POST", "/api/chats/pages/:name/chat", FeatureChats},
	{"POST", "/api/chats/pages/:name/errors", FeatureChats},
	{"PUT", "/api/chats/pages/:name/consent", FeatureChats},
	{"DELETE", "/api/chats/pages/:name/consent", FeatureChats},
	{"GET", "/api/chats/pages/shares/search", FeatureChats},
	{"GET", "/api/chats/pages/:name/shares", FeatureChats},
	{"PUT", "/api/chats/pages/:name/shares", FeatureChats},
	{"DELETE", "/api/chats/pages/:name/shares/:principal", FeatureChats},
	{"GET", "/api/chats/page-starters", FeatureChats},
	{"POST", "/api/chats/page-starters/:id/copy", FeatureChats},
	{"GET", "/api/chats/shared-folders", FeatureChats},
	{"GET", "/api/chats/shared-folders/:id", FeatureChats},
	{"GET", "/api/chats/shared-pages", FeatureChats},
	{"GET", "/api/chats/shared-pages/:folder/:name", FeatureChats},
	{"PUT", "/api/chats/shared-pages/:folder/:name/consent", FeatureChats},
	{"DELETE", "/api/chats/shared-pages/:folder/:name/consent", FeatureChats},
	{"GET", "/api/chats/shared-pages/:folder/:name/files", FeatureChats},
	{"GET", "/api/chats/shared-pages/:folder/:name/file", FeatureChats},
	{"PUT", "/api/chats/shared-pages/:folder/:name/file", FeatureChats},
	{"POST", "/api/chats/shared-pages/:folder/:name/chat", FeatureChats},
	{"GET", "/api/chats/context-files", FeatureChats},
	{"GET", "/api/chats/memory", FeatureChats},
	{"PUT", "/api/chats/memory", FeatureChats},
	{"GET", "/api/chats/memory/export", FeatureChats},
	{"DELETE", "/api/chats/memory", FeatureChats},
	{"GET", "/api/chats/providers", FeatureChats},
	{"GET", "/api/chats/providers/:slot", FeatureChats},
	{"PUT", "/api/chats/providers/:slot", FeatureChats},
	{"GET", "/api/chats/changes", FeatureChats},
	{"GET", "/api/chats/changes/audit", FeatureChats},
	{"GET", "/api/chats/changes/:id", FeatureChats},
	{"POST", "/api/chats/changes/:id/confirm", FeatureChats},
	{"POST", "/api/chats/changes/:id/dismiss", FeatureChats},
	{"POST", "/api/chats/changes/:id/undo", FeatureChats},
	{"GET", "/api/chats/triggers", FeatureTriggers},
	{"POST", "/api/chats/triggers", FeatureTriggers},
	{"GET", "/api/chats/triggers/preview", FeatureTriggers},
	{"GET", "/api/chats/triggers/destinations", FeatureTriggers},
	{"GET", "/api/chats/triggers/sources", FeatureTriggers},
	{"GET", "/api/chats/triggers/reminders", FeatureTriggers},
	{"GET", "/api/chats/triggers/proposals", FeatureTriggers},
	{"GET", "/api/chats/triggers/proposals/:id", FeatureTriggers},
	{"POST", "/api/chats/triggers/proposals/:id/undo", FeatureTriggers},
	{"POST", "/api/chats/triggers/proposals/:id/reopen", FeatureTriggers},
	{"POST", "/api/chats/triggers/proposals/:id/confirm", FeatureTriggers},
	{"PUT", "/api/chats/triggers/proposals/:id", FeatureTriggers},
	{"DELETE", "/api/chats/triggers/proposals/:id", FeatureTriggers},
	{"GET", "/api/chats/triggers/changes/:id", FeatureTriggers},
	{"POST", "/api/chats/triggers/changes/:id/apply", FeatureTriggers},
	{"POST", "/api/chats/triggers/changes/:id/undo", FeatureTriggers},
	{"DELETE", "/api/chats/triggers/changes/:id", FeatureTriggers},
	{"GET", "/api/chats/triggers/:id", FeatureTriggers},
	{"PUT", "/api/chats/triggers/:id", FeatureTriggers},
	{"DELETE", "/api/chats/triggers/:id", FeatureTriggers},
	{"POST", "/api/chats/triggers/:id/run", FeatureTriggers},
	{"POST", "/api/chats/triggers/:id/secret", FeatureTriggers},
	{"POST", "/api/chats/triggers/:id/enable", FeatureTriggers},
	{"POST", "/api/chats/triggers/:id/disable", FeatureTriggers},
	{"GET", "/api/chats/triggers/:id/runs", FeatureTriggers},
	{"GET", "/api/chats/triggers/:id/reminders", FeatureTriggers},
	{"PATCH", "/api/chats/triggers/:id/reminders/:rid", FeatureTriggers},
	{"DELETE", "/api/chats/triggers/:id/reminders/:rid", FeatureTriggers},
	{"GET", "/api/chats/push/key", FeatureChats},
	{"POST", "/api/chats/push/subscribe", FeatureChats},
	{"DELETE", "/api/chats/push/subscribe", FeatureChats},
	{"GET", "/api/chats/connectors", FeatureConnectors},
	{"GET", "/api/chats/connectors/kinds", FeatureConnectors},
	{"POST", "/api/chats/connectors", FeatureConnectors},
	{"GET", "/api/chats/connectors/:id", FeatureConnectors},
	{"PUT", "/api/chats/connectors/:id", FeatureConnectors},
	{"DELETE", "/api/chats/connectors/:id", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/share", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/enable", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/disable", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/test", FeatureConnectors},
	{"GET", "/api/chats/connectors/:id/senders", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/senders/:sender/allow", FeatureConnectors},
	{"GET", "/api/chats/connectors/:id/access", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/access/preview", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/pairing", FeatureConnectors},
	{"DELETE", "/api/chats/connectors/:id/paired/:sender", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/oauth/start", FeatureConnectors},
	{"POST", "/api/chats/connectors/:id/oauth/disconnect", FeatureConnectors},
	{"GET", "/api/chats/connectors/oauth/callback", FeatureConnectors},
	{"GET", "/api/chats/mcp-connectors", FeatureChats},
	{"POST", "/api/chats/mcp-connectors", FeatureChats},
	{"GET", "/api/chats/mcp-connectors/:id", FeatureChats},
	{"PUT", "/api/chats/mcp-connectors/:id", FeatureChats},
	{"DELETE", "/api/chats/mcp-connectors/:id", FeatureChats},
	{"POST", "/api/chats/mcp-connectors/:id/enable", FeatureChats},
	{"POST", "/api/chats/mcp-connectors/:id/disable", FeatureChats},
	{"POST", "/api/chats/mcp-connectors/:id/test", FeatureChats},
	{"GET", "/api/chats/:id/tools", FeatureChats},
	{"PUT", "/api/chats/:id/mcp", FeatureChats},
	{"GET", "/api/chats/:id/mcp/prompts", FeatureChats},
	{"POST", "/api/chats/:id/mcp/prompts", FeatureChats},
	{"GET", "/api/chats/:id/mcp/resources", FeatureChats},
	{"POST", "/api/chats/:id/mcp/resources/read", FeatureChats},
	{"GET", "/api/chats/:id/mcp-apps/resource", FeatureChats},
	{"POST", "/api/chats/:id/mcp-apps/call", FeatureChats},
	{"GET", "/api/chats/agents", FeatureAgents},
	{"POST", "/api/chats/agents", FeatureAgents},
	{"GET", "/api/chats/agents/templates", FeatureAgents},
	{"GET", "/api/chats/agents/builtin-grants", FeatureAgents},
	{"GET", "/api/chats/agents/addons/:addon/resources", FeatureAgents},
	{"POST", "/api/chats/agents/templates/:id/create", FeatureAgents},
	{"POST", "/api/chats/agents/import", FeatureAgents},
	{"GET", "/api/chats/agents/:id/export", FeatureAgents},
	{"GET", "/api/chats/agents/:id/runs", FeatureAgents},
	{"POST", "/api/chats/agents/:id/share", FeatureAgents},
	{"GET", "/api/chats/agents/:id/references", FeatureAgents},
	{"GET", "/api/chats/agents/:id/needs", FeatureAgents},
	{"GET", "/api/chats/agents/:id", FeatureAgents},
	{"PUT", "/api/chats/agents/:id/project", FeatureAgents},
	{"PUT", "/api/chats/agents/:id", FeatureAgents},
	{"DELETE", "/api/chats/agents/:id", FeatureAgents},
	{"POST", "/api/agent/tasks", FeatureMCPJobs},
	{"GET", "/api/agent/tasks", FeatureMCPJobs},
	{"GET", "/api/agent/tasks/:id", FeatureMCPJobs},
	{"PUT", "/api/agent/tasks/:id", FeatureMCPJobs},
	{"DELETE", "/api/agent/tasks/:id", FeatureMCPJobs},
	{"POST", "/api/agent/tasks/:name/execute", FeatureMCPJobs},
	{"POST", "/api/agent/jobs/execute", FeatureMCPJobs},
	{"GET", "/api/agent/jobs", FeatureMCPJobs},
	{"GET", "/api/agent/jobs/:id", FeatureMCPJobs},
	{"POST", "/api/agent/jobs/:id/cancel", FeatureMCPJobs},
	{"POST", "/api/agent/jobs/:id/rerun", FeatureMCPJobs},
	{"DELETE", "/api/agent/jobs/:id", FeatureMCPJobs},
	{"POST", "/api/motion/sessions", FeatureMotion},
	{"GET", "/api/motion/sessions/:id", FeatureMotion},
	{"DELETE", "/api/motion/sessions/:id", FeatureMotion},
	{"GET", "/api/motion/sessions/:id/poses", FeatureMotion},
	{"POST", "/api/motion/sessions/:id/tickets", FeatureMotion},
	// Plugins compatible with the Claude Code plugin format. Administrator
	// routes also need the administrator role (routes/plugins.go).
	{"GET", "/api/plugins/marketplaces", FeaturePlugins},
	{"POST", "/api/plugins/marketplaces", FeaturePlugins},
	{"PUT", "/api/plugins/marketplaces/:id", FeaturePlugins},
	{"DELETE", "/api/plugins/marketplaces/:id", FeaturePlugins},
	{"POST", "/api/plugins/marketplaces/:id/refresh", FeaturePlugins},
	{"GET", "/api/plugins/catalog", FeaturePlugins},
	{"GET", "/api/plugins/catalog/:marketplace/:name", FeaturePlugins},
	{"POST", "/api/plugins/inspect", FeaturePlugins},
	{"GET", "/api/plugins/inspect/:token/files/*", FeaturePlugins},
	{"GET", "/api/plugins/installs", FeaturePlugins},
	{"POST", "/api/plugins/installs", FeaturePlugins},
	{"GET", "/api/plugins/installs/:id", FeaturePlugins},
	{"DELETE", "/api/plugins/installs/:id", FeaturePlugins},
	{"GET", "/api/plugins/installs/:id/files/*", FeaturePlugins},
	{"POST", "/api/plugins/installs/:id/update/preview", FeaturePlugins},
	{"POST", "/api/plugins/installs/:id/update", FeaturePlugins},
	{"POST", "/api/plugins/installs/:id/rollback", FeaturePlugins},
	{"GET", "/api/plugins/installs/:id/me", FeaturePlugins},
	{"PUT", "/api/plugins/installs/:id/me", FeaturePlugins},
	{"POST", "/api/addons/dispatch", FeatureAddons},
	{"POST", "/api/addons/relay", FeatureAddons},
	{"POST", "/api/addons/proposals", FeatureAddons},
	{"GET", "/api/addons/proposals", FeatureAddons},
	{"GET", "/api/addons/proposals/:id", FeatureAddons},
	{"POST", "/api/addons/proposals/:id/confirm", FeatureAddons},
	{"POST", "/api/addons/proposals/:id/cancel", FeatureAddons},
	{"POST", "/api/addons/proposals/:id/reconcile", FeatureAddons},
	{"POST", "/api/addons/proposals/:id/resolve", FeatureAddons},
	{"GET", "/api/addons/resources/:resourceId/proposals", FeatureAddons},
	{"GET", "/api/addons/resources", FeatureAddons},
	{"POST", "/api/addons/resources", FeatureAddons},
	{"GET", "/api/addons/resources/:resourceId/grants", FeatureAddons},
	{"PUT", "/api/addons/resources/:resourceId/grants/:userId", FeatureAddons},
	{"DELETE", "/api/addons/resources/:resourceId/grants/:userId", FeatureAddons},
	{"GET", "/api/addons/resources/:resourceId/users", FeatureAddons},
	{"POST", "/api/addons/resources/:resourceId/rename", FeatureAddons},
	{"POST", "/api/addons/resources/:resourceId/delete", FeatureAddons},
	{"POST", "/api/addons/resources/:resourceId/apply", FeatureAddons},
	{"POST", "/api/addons/resources/:resourceId/changes/:changeId/undo", FeatureAddons},
	{"GET", "/api/addons/resources/:resourceId/operations/:operationId", FeatureAddons},
	{"GET", "/api/addons/conversations/:conversationId/selection/:addonId", FeatureAddons},
	{"PUT", "/api/addons/conversations/:conversationId/selection/:addonId", FeatureAddons},
	{"DELETE", "/api/addons/conversations/:conversationId/selection/:addonId", FeatureAddons},
	{"GET", "/api/addons/artifacts/:id", FeatureAddons},
	{"GET", "/api/addons/artifacts/:id/download", FeatureAddons},
	{"GET", "/api/addons/apps", FeatureAddons},
	{"GET", "/api/addons/apps/:id/icon", FeatureAddons},
	{"GET", "/api/addons/apps/:id/glyph", FeatureAddons},
	{"POST", "/api/addons/apps/:id/start", FeatureAddons},
	{"POST", "/api/addons/apps/:id/stop", FeatureAddons},
	{"GET", "/api/addons/:id/assets/:digest/*", FeatureAddons},
	{"GET", "/api/addons/:id/recovery", FeatureAddons},
	{"POST", "/api/addons/:id/recovery/backup", FeatureAddons},
	{"POST", "/api/addons/:id/recovery/verify", FeatureAddons},
	{"POST", "/api/addons/:id/recovery/restore", FeatureAddons},
	{"POST", "/api/addons/:id/recovery/delete-backup", FeatureAddons},
	{"POST", "/api/addons/:id/recovery/prune", FeatureAddons},
	{"POST", "/api/addons/:id/purge", FeatureAddons},
	{"GET", "/api/addons/:id/update", FeatureAddons},
	{"POST", "/api/addons/:id/update/check", FeatureAddons},
	{"POST", "/api/addons/:id/upgrade", FeatureAddons},
	{"POST", "/api/addons/files", FeatureAddons},
	{"GET", "/api/addons/files/:fileId", FeatureAddons},
	{"DELETE", "/api/addons/files/:fileId", FeatureAddons},
	{"GET", "/api/addons/host-grants", FeatureAddons},
	{"POST", "/api/addons/host-grants/preview", FeatureAddons},
	{"POST", "/api/addons/host-grants/install", FeatureAddons},
	{"POST", "/api/addons/host-grants/queue", FeatureAddons},
	{"PUT", "/api/addons/host-grants/blanket", FeatureAddons},
	{"PUT", "/api/addons/host-grants/deny", FeatureAddons},
	{"PUT", "/api/addons/host-grants/:addonId", FeatureAddons},
	{"DELETE", "/api/addons/host-grants/:addonId", FeatureAddons},
	// The sharing routes (/api/shares) have no row: a kind names the feature
	// its resources need, and the owner's policy checks it on every call.
	// Chat / Completions
	{"POST", "/v1/chat/completions", FeatureChat},
	{"POST", "/chat/completions", FeatureChat},
	{"POST", "/v1/completions", FeatureChat},
	{"POST", "/completions", FeatureChat},
	{"POST", "/v1/engines/:model/completions", FeatureChat},
	{"POST", "/v1/edits", FeatureChat},
	{"POST", "/edits", FeatureChat},

	// Anthropic
	{"POST", "/v1/messages", FeatureChat},
	{"POST", "/messages", FeatureChat},

	// Open Responses
	{"POST", "/v1/responses", FeatureChat},
	{"POST", "/responses", FeatureChat},
	{"GET", "/v1/responses", FeatureChat},
	{"GET", "/responses", FeatureChat},

	// Embeddings
	{"POST", "/v1/embeddings", FeatureEmbeddings},
	{"POST", "/embeddings", FeatureEmbeddings},
	{"POST", "/v1/engines/:model/embeddings", FeatureEmbeddings},

	// Images
	{"POST", "/v1/images/generations", FeatureImages},
	{"POST", "/images/generations", FeatureImages},
	{"POST", "/v1/images/inpainting", FeatureImages},
	{"POST", "/images/inpainting", FeatureImages},
	{"POST", "/v1/images/upscale", FeatureImages},
	{"POST", "/images/upscale", FeatureImages},

	// Audio transcription
	{"POST", "/v1/audio/transcriptions", FeatureAudioTranscription},
	{"POST", "/audio/transcriptions", FeatureAudioTranscription},

	// Audio diarization (speaker turns)
	{"POST", "/v1/audio/diarization", FeatureAudioDiarization},
	{"POST", "/audio/diarization", FeatureAudioDiarization},

	// Audio classification (sound-event tagging)
	{"POST", "/v1/audio/classification", FeatureAudioClassification},
	{"POST", "/audio/classification", FeatureAudioClassification},

	// Audio speech / TTS
	{"POST", "/v1/audio/speech", FeatureAudioSpeech},
	{"POST", "/audio/speech", FeatureAudioSpeech},
	{"POST", "/tts", FeatureAudioSpeech},
	{"GET", "/v1/audio/voices", FeatureAudioSpeech},
	{"GET", "/audio/voices", FeatureAudioSpeech},
	{"POST", "/v1/text-to-speech/:voice-id", FeatureAudioSpeech},
	{"GET", "/api/voice-profiles", FeatureAudioSpeech},
	{"GET", "/api/voice-profiles/:id/audio", FeatureAudioSpeech},
	{"POST", "/api/voice-profiles", FeatureAudioSpeech},
	{"DELETE", "/api/voice-profiles/:id", FeatureAudioSpeech},

	// VAD
	{"POST", "/vad", FeatureVAD},
	{"POST", "/v1/vad", FeatureVAD},

	// Detection
	{"POST", "/v1/detection", FeatureDetection},

	// Time-series forecasting
	{"POST", "/v1/forecast", FeatureForecast},

	// Decisions API (OpenAI and SystemOne wire contracts)
	{"POST", "/v1/decisions", FeatureDecisions},
	{"POST", "/v1/systemone", FeatureDecisions},
	{"POST", "/v1/systemone/permute", FeatureDecisions},
	{"POST", "/v1/systemone/separate", FeatureDecisions},

	// Face recognition
	{"POST", "/v1/face/verify", FeatureFaceRecognition},
	{"POST", "/v1/face/analyze", FeatureFaceRecognition},
	{"POST", "/v1/face/embed", FeatureFaceRecognition},
	{"POST", "/v1/face/register", FeatureFaceRecognition},
	{"POST", "/v1/face/identify", FeatureFaceRecognition},
	{"POST", "/v1/face/forget", FeatureFaceRecognition},

	// Voice (speaker) recognition
	{"POST", "/v1/voice/verify", FeatureVoiceRecognition},
	{"POST", "/v1/voice/analyze", FeatureVoiceRecognition},
	{"POST", "/v1/voice/embed", FeatureVoiceRecognition},
	{"POST", "/v1/voice/register", FeatureVoiceRecognition},
	{"POST", "/v1/voice/identify", FeatureVoiceRecognition},
	{"POST", "/v1/voice/forget", FeatureVoiceRecognition},

	// Audio transform (echo cancellation, noise suppression, voice conversion, etc.)
	{"POST", "/audio/transformations", FeatureAudioTransform},
	{"POST", "/audio/transform", FeatureAudioTransform},
	{"GET", "/audio/transformations/stream", FeatureAudioTransform},

	// Video
	{"POST", "/video", FeatureVideo},

	// 3D generation
	{"POST", "/3d/generations", Feature3D},
	{"POST", "/3d/remesh", Feature3D},
	{"POST", "/3d/animate", Feature3D},

	// Sound generation
	{"POST", "/v1/sound-generation", FeatureSound},

	// Realtime
	{"GET", "/v1/realtime", FeatureRealtime},
	{"POST", "/v1/realtime/sessions", FeatureRealtime},
	{"POST", "/v1/realtime/transcription_session", FeatureRealtime},
	{"POST", "/v1/realtime/calls", FeatureRealtime},

	// MCP
	{"POST", "/v1/mcp/chat/completions", FeatureMCP},
	{"POST", "/mcp/v1/chat/completions", FeatureMCP},
	{"POST", "/mcp/chat/completions", FeatureMCP},

	// Tokenize
	{"POST", "/v1/tokenize", FeatureTokenize},
	{"POST", "/v1/detokenize", FeatureTokenize},

	// Rerank
	{"POST", "/v1/rerank", FeatureRerank},

	// Moderation
	{"POST", "/v1/moderations", FeatureModeration},
	{"POST", "/moderations", FeatureModeration},

	// Stores
	{"POST", "/stores/set", FeatureStores},
	{"POST", "/stores/delete", FeatureStores},
	{"POST", "/stores/get", FeatureStores},
	{"POST", "/stores/find", FeatureStores},

	// Fine-tuning
	{"GET", "/api/fine-tuning/status", FeatureFineTuning},
	{"POST", "/api/fine-tuning/jobs", FeatureFineTuning},
	{"GET", "/api/fine-tuning/jobs", FeatureFineTuning},
	{"GET", "/api/fine-tuning/jobs/:id", FeatureFineTuning},
	{"POST", "/api/fine-tuning/jobs/:id/stop", FeatureFineTuning},
	{"DELETE", "/api/fine-tuning/jobs/:id", FeatureFineTuning},
	{"GET", "/api/fine-tuning/jobs/:id/progress", FeatureFineTuning},
	{"GET", "/api/fine-tuning/jobs/:id/checkpoints", FeatureFineTuning},
	{"POST", "/api/fine-tuning/jobs/:id/export", FeatureFineTuning},
	{"GET", "/api/fine-tuning/jobs/:id/download", FeatureFineTuning},
	{"POST", "/api/fine-tuning/datasets", FeatureFineTuning},

	// PII analyze/redact service (the events log stays admin-gated in-handler)
	{"POST", "/api/pii/analyze", FeaturePIIFilter},
	{"POST", "/api/pii/redact", FeaturePIIFilter},

	// Quantization
	{"GET", "/api/quantization/status", FeatureQuantization},
	{"POST", "/api/quantization/jobs", FeatureQuantization},
	{"GET", "/api/quantization/jobs", FeatureQuantization},
	{"GET", "/api/quantization/jobs/:id", FeatureQuantization},
	{"POST", "/api/quantization/jobs/:id/stop", FeatureQuantization},
	{"DELETE", "/api/quantization/jobs/:id", FeatureQuantization},
	{"GET", "/api/quantization/jobs/:id/progress", FeatureQuantization},
	{"POST", "/api/quantization/jobs/:id/import", FeatureQuantization},
	{"GET", "/api/quantization/jobs/:id/download", FeatureQuantization},
}

// FeatureMeta describes a feature for the admin API/UI.
type FeatureMeta struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// DefaultValue is the value a user gets when their permission map does
	// not name the feature. The metas functions give the built-in default;
	// EffectiveFeatureMetas gives the one in force.
	DefaultValue bool `json:"default"`
	// ConfigurableDefault marks a feature whose default an administrator may
	// change (PUT /api/auth/admin/features/:feature/default).
	ConfigurableDefault bool `json:"configurable"`
}

// AgentFeatureMetas returns metadata for agent features.
func AgentFeatureMetas() []FeatureMeta {
	return []FeatureMeta{
		{FeatureCollections, "Collections", false, false},
		{FeatureLocalAIAssistant, "LocalAI Assistant", false, false},
		{FeatureAgents, "Saved agents", false, false},
		{FeatureTriggers, "Scheduled triggers", false, false},
		{FeatureConnectors, "Chat connectors", false, false},
		{FeatureMCPJobs, "Agent tasks and jobs", false, false},
		{FeaturePages, "Pages (HTML pages in the workspace)", false, false},
	}
}

// GeneralFeatureMetas returns metadata for general features.
func GeneralFeatureMetas() []FeatureMeta {
	return []FeatureMeta{
		{FeatureAddons, "Addons", false, false},
		{FeatureFineTuning, "Fine-Tuning", false, false},
		{FeatureQuantization, "Quantization", false, false},
		{Key: FeatureP2PPair, Label: "Pair own devices (P2P)", DefaultValue: false, ConfigurableDefault: true},
		{FeaturePlugins, "Plugins", true, false},
	}
}

// APIFeatureMetas returns metadata for API endpoint features.
func APIFeatureMetas() []FeatureMeta {
	return []FeatureMeta{
		{FeatureChat, "Chat Completions", true, false},
		{FeatureImages, "Image Generation", true, false},
		{FeatureAudioSpeech, "Audio Speech / TTS", true, false},
		{FeatureAudioTranscription, "Audio Transcription", true, false},
		{FeatureAudioDiarization, "Audio Diarization", true, false},
		{FeatureAudioClassification, "Audio Classification", true, false},
		{FeatureVAD, "Voice Activity Detection", true, false},
		{FeatureDetection, "Detection", true, false},
		{FeatureVideo, "Video Generation", true, false},
		{Feature3D, "3D Generation", true, false},
		{FeatureMotion, "Motion Capture", true, false},
		{FeatureChats, "Chats", true, false},
		{FeatureEmbeddings, "Embeddings", true, false},
		{FeatureSound, "Sound Generation", true, false},
		{FeatureRealtime, "Realtime", true, false},
		{FeatureModeration, "Moderation", true, false},
		{FeatureRerank, "Rerank", true, false},
		{FeatureTokenize, "Tokenize", true, false},
		{FeatureMCP, "MCP", true, false},
		{FeatureStores, "Stores", true, false},
		{FeatureFaceRecognition, "Face Recognition", true, false},
		{FeatureVoiceRecognition, "Voice Recognition", true, false},
		{FeatureAudioTransform, "Audio Transform", true, false},
		{FeaturePIIFilter, "PII Analyze / Redact", true, false},
		{FeatureDecisions, "Decisions", true, false},
		{FeatureForecast, "Forecast", true, false},
	}
}
