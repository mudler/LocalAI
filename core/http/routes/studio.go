package routes

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	studioendpoint "github.com/mudler/LocalAI/core/http/endpoints/studio"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"gorm.io/gorm"
)

// NewStudioModelChecker says whether a user may start a conversation with a
// model: it must be a model this instance has (an alias counts when its target
// resolves), and the user's model allowlist, when they have one, must include
// the name they chose. The allowlist is matched against that name, an alias
// or not, exactly as the request middleware does. The chat route checks the allowlist again
// on every request, so this only gives an early, clear answer.
func NewStudioModelChecker(app *application.Application) studioendpoint.ModelChecker {
	return studioendpoint.ModelCheckerFunc(func(_ context.Context, user *auth.User, model string) error {
		if err := checkStudioModelResolves(app.ModelConfigLoader(), model); err != nil {
			return err
		}
		if db := app.AuthDB(); db != nil && user != nil && !auth.IsModelAllowed(db, user, model) {
			return studioendpoint.ErrModelNotAllowed
		}
		return nil
	})
}

// NewStudioOAuth wires the OAuth routes of the connections to the add-on
// gateway of app: the owner serves them, in this process or through the
// carrier. Without a gateway they answer 503.
func NewStudioOAuth(app *application.Application) studioendpoint.HandlerOption {
	return studioendpoint.WithOAuth(studioendpoint.OAuthConfig{Mode: app.AddonOwnershipMode(), Dispatcher: func() studioendpoint.OAuthDispatcher {
		if g := app.AddonGateway(); g != nil {
			return g
		}
		return nil
	}})
}

// NewStudioTypedMessages lets the message routes tell what a person typed at
// the web UI from what a program posted.
func NewStudioTypedMessages(app *application.Application) studioendpoint.HandlerOption {
	return studioendpoint.WithTypedMessages(func() bool {
		return app.AuthDB() != nil || len(app.ApplicationConfig().ApiKeys) > 0
	})
}

// NewStudioIncognito gives the chat list the server's incognito setting.
func NewStudioIncognito(app *application.Application) studioendpoint.HandlerOption {
	return studioendpoint.WithIncognito(func() schema.ChatsIncognito {
		cfg := app.ApplicationConfig()
		return schema.ChatsIncognito{Policy: string(cfg.IncognitoPolicy()), MaxLevel: cfg.IncognitoMaxLevel().String()}
	})
}

// NewStudioRemoteFiles lets the files routes read the folder shares that
// paired instances offer and this one mounted (the remote parameter).
func NewStudioRemoteFiles(app *application.Application) studioendpoint.HandlerOption {
	return studioendpoint.WithRemoteFiles(app.P2PShares())
}

// NewStudioUserLookup lets the project routes check that the user an
// administrator names (?user_id=) is a user of this instance. Without an auth
// database no user is known.
func NewStudioUserLookup(app *application.Application) studioendpoint.HandlerOption {
	return studioendpoint.WithUserLookup(func(ctx context.Context, id string) (bool, error) {
		db := app.AuthDB()
		if db == nil {
			return false, nil
		}
		return StudioUserLookup(db)(ctx, id)
	})
}

// StudioUserLookup reports whether id names an active user. A disabled user
// cannot sign in (the session check requires the same status), so an
// administrator cannot view or act as them either: the project routes answer
// 404 "user not found", which also ends the View as mode in the web UI.
func StudioUserLookup(db *gorm.DB) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, id string) (bool, error) {
		var n int64
		err := db.WithContext(ctx).Model(&auth.User{}).Where("id = ? AND status = ?", id, auth.StatusActive).Count(&n).Error
		return n > 0, err
	}
}

// checkStudioModelResolves rejects a model with no config and an alias that
// points nowhere, so a broken alias is refused when it is saved and not when
// the first message fails.
func checkStudioModelResolves(cl *config.ModelConfigLoader, model string) error {
	cfg, ok := cl.GetModelConfig(model)
	if !ok {
		return studioendpoint.ErrUnknownModel
	}
	if _, _, err := cl.ResolveAlias(&cfg); err != nil {
		return studioendpoint.ErrUnknownModel
	}
	return nil
}

// RegisterStudioRoutes registers the chats API. Without a service (the chats
// are switched off or could not start) every /api/chats, /api/workspace and
// /api/agent path answers 404 with the reason, so a client sees "off" and not a missing route. Authentication and
// the feature gates come from the global middleware and the route-feature
// registry, so no route carries its own; the administrator routes take adminMw.
func RegisterStudioRoutes(e *echo.Echo, svc *studiosvc.Service, models studioendpoint.ModelChecker, adminMw echo.MiddlewareFunc, opts ...studioendpoint.HandlerOption) {
	if svc == nil {
		off := func(c echo.Context) error {
			return c.JSON(http.StatusNotFound, schema.ErrorResponse{Error: &schema.APIError{
				Message: "the chats are turned off on this server", Code: http.StatusNotFound, Type: "chats_off"}})
		}
		e.Any("/api/chats", off)
		e.Any("/api/chats/*", off)
		e.Any("/api/workspace/*", off)
		// The jobs API of the saved agents is part of the chats too.
		e.Any("/api/agent/*", off)
		return
	}
	h := studioendpoint.New(svc, models).Apply(opts...)
	const base = "/api/chats"
	// The files routes come before the "/:id" ones; "files" is not a chat id.
	// The administrator's view of every user's agents, triggers and connectors.
	// "admin" is not a chat id, and the static segment wins over "/:id".
	e.GET(base+"/admin/agents", h.AdminListAgents, adminMw)
	e.DELETE(base+"/admin/agents/:id", h.AdminDeleteAgent, adminMw)
	e.GET(base+"/admin/triggers", h.AdminListTriggers, adminMw)
	e.GET(base+"/admin/triggers/:id/runs", h.AdminTriggerRuns, adminMw)
	e.POST(base+"/admin/triggers/:id/disable", h.AdminDisableTrigger, adminMw)
	e.DELETE(base+"/admin/triggers/:id", h.AdminDeleteTrigger, adminMw)
	e.GET(base+"/admin/workflows", h.AdminListWorkflows, adminMw)
	e.GET(base+"/admin/workflows/:id/runs", h.AdminWorkflowRuns, adminMw)
	e.POST(base+"/admin/workflows/:id/disable", h.AdminDisableWorkflow, adminMw)
	e.DELETE(base+"/admin/workflows/:id", h.AdminDeleteWorkflow, adminMw)
	e.GET(base+"/admin/connectors", h.AdminListConnectors, adminMw)
	e.POST(base+"/admin/web/test", h.AdminTestWebSearch, adminMw)
	e.POST(base+"/admin/connectors/:id/disable", h.AdminDisableConnector, adminMw)
	e.DELETE(base+"/admin/connectors/:id", h.AdminDeleteConnector, adminMw)
	// The OAuth client of an add-on; saving it approves the add-on's login.
	e.GET(base+"/admin/oauth-clients/:addonId", h.GetOAuthClient, adminMw)
	e.PUT(base+"/admin/oauth-clients/:addonId", h.PutOAuthClient, adminMw)
	// The shared folders and who may use them. "restore" and "events" are not
	// folder ids; the static segments win over "/:id".
	e.GET(base+"/admin/shared-folders", h.AdminListSharedFolders, adminMw)
	e.POST(base+"/admin/shared-folders", h.AdminCreateSharedFolder, adminMw)
	e.POST(base+"/admin/shared-folders/restore", h.AdminRestoreSharedFolder, adminMw)
	e.GET(base+"/admin/shared-folders/events", h.AdminSharedFolderEvents, adminMw)
	// The built-in chat tools (Settings > Tools) and the audit of the commands
	// the built-in bash ran on this machine.
	e.GET(base+"/admin/tools", h.AdminBuiltinTools, adminMw)
	e.GET(base+"/admin/host-exec/events", h.AdminHostExecEvents, adminMw)
	// The network of the Sandbox commands, and its audit.
	e.GET(base+"/admin/egress", h.AdminEgress, adminMw)
	e.GET(base+"/admin/egress/events", h.AdminEgressEvents, adminMw)
	// The sandbox profiles and their images, for the policy page.
	e.GET(base+"/admin/sandbox-profiles", h.AdminSandboxProfiles, adminMw)
	e.POST(base+"/admin/sandbox-profiles/:profile/prepare", h.PrepareSandboxProfile, adminMw)
	e.GET(base+"/admin/shared-folders/:id", h.AdminGetSharedFolder, adminMw)
	e.PATCH(base+"/admin/shared-folders/:id", h.AdminRenameSharedFolder, adminMw)
	e.DELETE(base+"/admin/shared-folders/:id", h.AdminDeleteSharedFolder, adminMw)
	e.PUT(base+"/admin/shared-folders/:id/members/:principal", h.AdminSetSharedFolderMember, adminMw)
	e.DELETE(base+"/admin/shared-folders/:id/members/:principal", h.AdminRemoveSharedFolderMember, adminMw)
	// The agent tasks and jobs keep the paths they had on master. They are
	// gated by the mcp_jobs feature in the route-feature registry.
	const agent = "/api/agent"
	e.POST(agent+"/tasks", h.CreateTask)
	e.GET(agent+"/tasks", h.ListTasks)
	e.GET(agent+"/tasks/:id", h.GetTask)
	e.PUT(agent+"/tasks/:id", h.UpdateTask)
	e.DELETE(agent+"/tasks/:id", h.DeleteTask)
	e.POST(agent+"/tasks/:name/execute", h.ExecuteTaskByName)
	e.POST(agent+"/jobs/execute", h.ExecuteJob)
	e.GET(agent+"/jobs", h.ListJobs)
	e.GET(agent+"/jobs/:id", h.GetJob)
	e.POST(agent+"/jobs/:id/cancel", h.CancelJob)
	e.POST(agent+"/jobs/:id/rerun", h.RerunJob)
	e.DELETE(agent+"/jobs/:id", h.DeleteJob)
	// The projects of the user. "projects" is not a chat id; the static
	// segment wins over "/:id". The two PUT routes that put a chat in projects
	// are with the other "/:id/..." routes below.
	e.GET(base+"/projects", h.ListProjects)
	e.POST(base+"/projects", h.CreateProject)
	// Projects of other people shared with the caller. These static routes
	// come before "/projects/:id", which would take "shared" as an id.
	e.GET(base+"/projects/shared", h.ListSharedProjects)
	e.GET(base+"/projects/shared/:ref", h.GetSharedProject)
	e.GET(base+"/projects/shared/:ref/memory", h.GetSharedProjectMemory)
	e.GET(base+"/projects/:id", h.GetProject)
	e.PATCH(base+"/projects/:id", h.UpdateProject)
	e.DELETE(base+"/projects/:id", h.DeleteProject)
	e.POST(base+"/projects/:id/archive", h.ArchiveProject)
	e.POST(base+"/projects/:id/restore", h.RestoreProject)
	e.GET(base+"/projects/:id/memory", h.GetProjectMemory)
	e.PUT(base+"/projects/:id/memory/:file", h.PutProjectMemory)
	e.GET(base+"/projects/:id/chats", h.ListProjectChats)
	e.GET(base+"/projects/:id/agents", h.ListProjectAgents)
	e.GET(base+"/projects/:id/connections", h.ListProjectConnections)
	e.GET(base+"/projects/:id/triggers", h.ListProjectTriggers)
	e.GET(base+"/projects/:id/loops", h.ListProjectLoops)
	e.GET(base+"/files", h.ListFiles)
	e.DELETE(base+"/files", h.DeleteFile)
	e.GET(base+"/files/content", h.GetFileContent)
	e.GET(base+"/files/preview", h.PreviewFile)
	e.PUT(base+"/files/content", h.PutFileContent)
	e.POST(base+"/files/folders", h.CreateFolder)
	e.POST(base+"/files/move", h.MoveFile)
	e.GET(base+"/files/trash", h.Trash)
	e.GET(base+"/files/trash/count", h.TrashCount)
	e.GET(base+"/files/trash/entries", h.TrashEntries)
	e.GET(base+"/files/trash/preview", h.TrashPreview)
	e.DELETE(base+"/files/trash", h.EmptyTrash)
	e.DELETE(base+"/files/trash/:rev", h.PurgeTrashEntry)
	e.POST(base+"/files/extract", h.ExtractFile)
	e.POST(base+"/files/undo", h.UndoFiles)
	e.GET(base+"/files/history", h.FileHistory)
	// A person shares the folders of their own home (never a tool).
	e.GET(base+"/files/shares", h.ListFolderShares)
	e.POST(base+"/files/shares", h.FindFolderShare)
	e.GET(base+"/files/shares/:id/grants", h.ListFolderGrants)
	e.PUT(base+"/files/shares/:id/grants/:principal", h.SetFolderGrant)
	e.DELETE(base+"/files/shares/:id/grants/:principal", h.RevokeFolderGrant)
	e.GET(base+"/files/shares/:id/users", h.SearchFolderShareUsers)
	e.GET(base+"/wellknown/:name", h.GetWellKnown)
	e.PUT(base+"/wellknown/:name", h.PutWellKnown)
	e.POST(base+"/wellknown/:name/revert", h.RevertWellKnown)
	e.GET(base+"/wellknown/:name/schema", h.WellKnownSchema)
	e.GET(base+"/wellknown/:name/versions", h.WellKnownVersions)
	e.GET(base+"/skills", h.ListSkills)
	e.POST(base+"/skills", h.CreateSkill)
	e.POST(base+"/skills/import", h.ImportSkills)
	e.GET(base+"/skills/personal/:name/export", h.ExportSkill)
	e.GET(base+"/skills/:layer/:name", h.GetSkill)
	e.PUT(base+"/skills/:layer/:name", h.UpdateSkill)
	e.DELETE(base+"/skills/:layer/:name", h.DeleteSkill)
	// What a chat that does not exist yet could switch; "draft" is not a chat id.
	e.GET(base+"/draft/tools", h.DraftTools)
	e.GET(base+"/draft/addons", h.DraftAddons)
	e.GET(base+"/draft/egress", h.DraftEgress)
	e.GET(base+"/draft/reach", h.DraftReach)
	e.PUT(base+"/:id/skills", h.SetChatSkills)
	e.PUT(base+"/:id/project", h.SetChatProject)
	e.PUT(base+"/:id/projects", h.SetChatPulledProjects)
	e.GET(base+"/:id/addons", h.ListChatAddons)
	e.PUT(base+"/:id/addons", h.SetChatAddons)
	e.PUT(base+"/:id/connections", h.SetChatConnection)
	e.POST(base+"/:id/host-exec/consent", h.HostExecConsent)
	e.GET(base+"/sandbox-profiles", h.SandboxProfileChoices)
	e.GET(base+"/:id/sandbox-profile", h.GetSandboxProfile)
	e.PUT(base+"/:id/sandbox-profile", h.PutSandboxProfile)
	e.GET(base+"/host-commands", h.DraftHostCommands)
	e.GET(base+"/:id/host-commands", h.GetHostCommands)
	e.PUT(base+"/:id/host-commands", h.PutHostCommands)
	e.GET(base+"/:id/egress", h.GetEgress)
	e.GET(base+"/:id/reach", h.GetReach)
	e.PUT(base+"/:id/egress", h.PutEgress)
	e.PUT(base+"/:id/egress/destination-denials/:host/:port", h.DenyDestination)
	e.DELETE(base+"/:id/egress/destination-denials/:host/:port", h.DeleteDestinationDenial)
	e.DELETE(base+"/:id/egress/rules/:host/:port", h.DeleteEgressRule)
	e.POST(base+"/:id/egress/consent", h.EgressConsent)
	e.GET(base+"/files/search", h.SearchFiles)
	// The pages of the workspace: the chats feature lets the request in, and
	// the handlers check the pages feature too.
	e.GET(base+"/pages", h.ListPages)
	e.GET(base+"/pages/:name", h.GetPage)
	e.GET(base+"/pages/:name/files", h.ListPageFiles)
	e.GET(base+"/pages/:name/file", h.ReadPageFile)
	e.PUT(base+"/pages/:name/file", h.WritePageFile)
	e.POST(base+"/pages/:name/chat", h.SendFromPage)
	e.POST(base+"/pages/:name/ai", h.PageAI)
	e.POST(base+"/pages/:name/errors", h.ReportPageError)
	e.PUT(base+"/pages/:name/consent", h.AllowOwnPage)
	e.DELETE(base+"/pages/:name/consent", h.RevokeOwnPage)
	// The author grants of a page: the owner's own browser session only, never
	// a tool. The route without an id is for a grant that has none.
	e.GET(base+"/pages/:name/grants", h.ListPageGrants)
	e.PUT(base+"/pages/:name/grants/published", h.PublishPageGrant)
	e.DELETE(base+"/pages/:name/grants/published/:kind/:id", h.RevokePageGrant)
	// A person shares one page of their own home (never a tool).
	e.GET(base+"/pages/shares/search", h.SearchPageShareUsers)
	e.GET(base+"/pages/:name/shares", h.ListPageShares)
	e.PUT(base+"/pages/:name/shares", h.SetPageShare)
	e.DELETE(base+"/pages/:name/shares/:principal", h.RevokePageShare)
	// The pages of the caller's shared folders, by folder id and name, and the
	// caller's consent to the version that runs.
	// The folders an administrator, or another person, shared with the caller.
	e.GET(base+"/shared-folders", h.ListMySharedFolders)
	e.GET(base+"/shared-folders/:id", h.GetMySharedFolder)
	e.GET(base+"/shared-pages", h.ListSharedPages)
	e.GET(base+"/shared-pages/:folder/:name", h.GetSharedPage)
	e.PUT(base+"/shared-pages/:folder/:name/consent", h.AllowSharedPage)
	e.DELETE(base+"/shared-pages/:folder/:name/consent", h.RevokeSharedPage)
	e.GET(base+"/shared-pages/:folder/:name/files", h.ListSharedPageFiles)
	e.GET(base+"/shared-pages/:folder/:name/file", h.ReadSharedPageFile)
	e.PUT(base+"/shared-pages/:folder/:name/file", h.WriteSharedPageFile)
	e.POST(base+"/shared-pages/:folder/:name/chat", h.SendFromSharedPage)
	e.POST(base+"/shared-pages/:folder/:name/ai", h.SharedPageAI)
	e.GET(base+"/page-starters", h.ListPageStarters)
	e.POST(base+"/page-starters/:id/copy", h.CopyPageStarter)
	e.GET(base+"/conversion", h.Conversion)
	e.POST(base+"/import/browser", h.ImportBrowserChats)
	// The change feed of the user's files belongs to the chats feature: the
	// files are the chats' workspace.
	e.GET("/api/workspace/events", h.WorkspaceEvents)
	e.GET(base+"/context-files", h.ListContextFiles)
	e.GET(base+"/memory", h.GetMemory)
	e.PUT(base+"/memory", h.PutMemory)
	e.GET(base+"/memory/export", h.ExportMemory)
	e.DELETE(base+"/memory", h.ForgetMemory)
	e.GET(base+"/providers", h.ListProviders)
	e.GET(base+"/providers/:slot", h.GetProvider)
	e.PUT(base+"/providers/:slot", h.PutProvider)
	e.GET(base+"/changes", h.ListChanges)
	e.GET(base+"/changes/audit", h.ChangeAudit)
	e.GET(base+"/changes/:id", h.GetChange)
	e.POST(base+"/changes/:id/confirm", h.ConfirmChange)
	e.POST(base+"/changes/:id/dismiss", h.DismissChange)
	e.POST(base+"/changes/:id/undo", h.UndoChange)
	e.GET(base+"/triggers", h.ListTriggers)
	e.POST(base+"/triggers", h.CreateTrigger)
	// Public: the secret of the trigger is the credential (see auth.isEventHookPath).
	e.POST(base+"/triggers/:id/hook", h.TriggerHook)
	e.GET(base+"/triggers/preview", h.PreviewTrigger)
	e.GET(base+"/triggers/destinations", h.TriggerDestinations)
	e.GET(base+"/triggers/sources", h.WatchSources)
	e.GET(base+"/automations", h.ListAutomations)
	e.GET(base+"/automations/catalog", h.AutomationCatalog)
	e.POST(base+"/automations/import", h.ImportAutomation)
	e.GET(base+"/triggers/:id/export", h.ExportTrigger)
	e.GET(base+"/triggers/:id/sample", h.GetTriggerSample)
	e.POST(base+"/triggers/:id/sample", h.StartTriggerSample)
	e.DELETE(base+"/triggers/:id/sample", h.StopTriggerSample)
	e.POST(base+"/automations/catalog/describe", h.DescribeAutomationEvent)
	registerWorkflowRoutes(e, h, base)
	e.GET(base+"/triggers/reminders", h.SourceReminders)
	e.GET(base+"/triggers/proposals", h.ListTriggerProposals)
	e.GET(base+"/triggers/proposals/:id", h.GetTriggerProposal)
	e.POST(base+"/triggers/proposals/:id/undo", h.UndoTriggerProposal)
	e.POST(base+"/triggers/proposals/:id/reopen", h.ReopenTriggerProposal)
	e.POST(base+"/triggers/proposals/:id/confirm", h.ConfirmTriggerProposal)
	e.PUT(base+"/triggers/proposals/:id", h.EditTriggerProposal)
	e.DELETE(base+"/triggers/proposals/:id", h.DismissTriggerProposal)
	e.GET(base+"/triggers/changes/:id", h.GetTriggerChange)
	e.POST(base+"/triggers/changes/:id/apply", h.ApplyTriggerChange)
	e.POST(base+"/triggers/changes/:id/undo", h.UndoTriggerChange)
	e.DELETE(base+"/triggers/changes/:id", h.DismissTriggerChange)
	e.GET(base+"/triggers/:id", h.GetTrigger)
	e.PUT(base+"/triggers/:id", h.UpdateTrigger)
	e.DELETE(base+"/triggers/:id", h.DeleteTrigger)
	e.POST(base+"/triggers/:id/run", h.RunTrigger)
	e.POST(base+"/triggers/:id/secret", h.RotateTriggerSecret)
	e.POST(base+"/triggers/:id/enable", h.EnableTrigger)
	e.POST(base+"/triggers/:id/disable", h.DisableTrigger)
	e.GET(base+"/triggers/:id/runs", h.TriggerRuns)
	e.GET(base+"/triggers/:id/reminders", h.WatchReminders)
	e.PATCH(base+"/triggers/:id/reminders/:rid", h.PatchWatchReminder)
	e.DELETE(base+"/triggers/:id/reminders/:rid", h.DeleteWatchReminder)
	e.GET(base+"/connectors", h.ListConnectors)
	e.GET(base+"/connectors/kinds", h.ConnectorKinds)
	e.POST(base+"/connectors", h.CreateConnector)
	e.GET(base+"/connectors/:id", h.GetConnector)
	e.PUT(base+"/connectors/:id", h.UpdateConnector)
	e.DELETE(base+"/connectors/:id", h.DeleteConnector)
	e.POST(base+"/connectors/:id/share", h.ShareConnector)
	e.POST(base+"/connectors/:id/enable", h.EnableConnector)
	e.POST(base+"/connectors/:id/disable", h.DisableConnector)
	e.POST(base+"/connectors/:id/test", h.TestConnector)
	e.GET(base+"/connectors/:id/senders", h.ConnectorSenders)
	e.POST(base+"/connectors/:id/senders/:sender/allow", h.AllowConnectorSender)
	e.GET(base+"/connectors/:id/notify", h.GetConnectorNotify)
	e.PUT(base+"/connectors/:id/notify", h.SetConnectorNotify)
	e.GET(base+"/connectors/:id/access", h.ConnectorAccess)
	e.POST(base+"/connectors/:id/access/preview", h.ConnectorAccessPreview)
	e.POST(base+"/connectors/:id/pairing", h.StartConnectorPairing)
	e.PUT(base+"/connectors/:id/paired/:sender", h.SetConnectorPaired)
	e.DELETE(base+"/connectors/:id/paired/:sender", h.RemoveConnectorPaired)
	// The OAuth logins of the connections. "oauth" is not a binding id: the
	// static segment wins over "/:id", so the one callback of every add-on
	// never reaches a binding route.
	e.POST(base+"/connectors/:id/oauth/start", h.StartConnectorOAuth)
	e.POST(base+"/connectors/:id/oauth/disconnect", h.DisconnectConnectorOAuth)
	e.GET(base+"/connectors/oauth/callback", h.ConnectorOAuthCallback)
	e.GET(studioendpoint.MCPClientPath, studioendpoint.MCPClientDocument)
	e.POST(base+"/mcp-connectors/:id/oauth/start", h.StartMCPOAuth)
	e.POST(base+"/mcp-connectors/:id/oauth/disconnect", h.DisconnectMCPOAuth)
	e.GET(studioendpoint.MCPCallbackPath, h.MCPOAuthCallback)
	e.GET(base+"/mcp-connectors", h.ListMCPConnectors)
	e.POST(base+"/mcp-connectors", h.CreateMCPConnector)
	e.GET(base+"/mcp-connectors/:id", h.GetMCPConnector)
	e.PUT(base+"/mcp-connectors/:id", h.UpdateMCPConnector)
	e.DELETE(base+"/mcp-connectors/:id", h.DeleteMCPConnector)
	e.POST(base+"/mcp-connectors/:id/enable", h.EnableMCPConnector)
	e.POST(base+"/mcp-connectors/:id/disable", h.DisableMCPConnector)
	e.POST(base+"/mcp-connectors/:id/test", h.TestMCPConnector)
	e.GET(base+"/:id/tools", h.ListChatTools)
	e.PUT(base+"/:id/mcp", h.SetChatMCP)
	e.PUT(base+"/:id/builtins", h.SetChatBuiltins)
	e.GET(base+"/:id/mcp/prompts", h.MCPPrompts)
	e.POST(base+"/:id/mcp/prompts", h.MCPExpandPrompt)
	e.GET(base+"/:id/mcp/resources", h.MCPResources)
	e.POST(base+"/:id/mcp/resources/read", h.MCPReadResource)
	e.GET(base+"/:id/mcp-apps/resource", h.GetMCPAppResource)
	e.POST(base+"/:id/mcp-apps/call", h.CallMCPAppTool)
	e.GET(base+"/agents/templates", h.AgentTemplates)
	e.GET(base+"/agents/builtin-grants", h.BuiltinGrants)
	e.GET(base+"/agents/addons/:addon/resources", h.ListAgentResourceChoices)
	e.POST(base+"/agents/templates/:id/create", h.CreateAgentFromTemplate)
	e.POST(base+"/agents/import", h.ImportAgent)
	e.GET(base+"/agents/:id/export", h.ExportAgent)
	e.GET(base+"/agents/:id/runs", h.AgentRuns)
	e.POST(base+"/agents/:id/share", h.ShareAgent)
	e.GET(base+"/agents/:id/references", h.AgentReferences)
	e.GET(base+"/agents/:id/automations", h.AgentAutomations)
	e.GET(base+"/agents/:id/needs", h.AgentNeeds)
	e.GET(base+"/agents", h.ListAgents)
	e.POST(base+"/agents", h.CreateAgent)
	e.GET(base+"/agents/:id", h.GetAgent)
	e.PUT(base+"/agents/:id/project", h.MoveAgentProject)
	e.PUT(base+"/agents/:id", h.UpdateAgent)
	e.POST(base+"/agents/:id/pause", h.PauseAgent)
	e.POST(base+"/agents/:id/resume", h.ResumeAgent)
	e.DELETE(base+"/agents/:id", h.DeleteAgent)
	e.POST(base, h.Create)
	e.GET(base, h.List)
	e.GET(base+"/search", h.Search)
	e.POST(base+"/import", h.Import)
	e.GET(base+"/:id", h.Get)
	e.PATCH(base+"/:id", h.Update)
	e.POST(base+"/:id/regenerate", h.Regenerate)
	e.POST(base+"/:id/resume", h.Resume)
	e.POST(base+"/:id/messages/:seq/edit", h.EditMessage)
	e.POST(base+"/:id/fork", h.Fork)
	e.GET(base+"/:id/export", h.Export)
	e.GET(base+"/:id/trace", h.Trace)
	e.GET(base+"/:id/files", h.ChatFiles)
	e.GET(base+"/:id/output/:file/:name", h.ChatOutput)
	e.GET(base+"/:id/agents", h.SubAgents)
	e.GET(base+"/:id/agents/:agent_id/messages", h.SubAgentMessages)
	e.POST(base+"/:id/agents/:agent_id/stop", h.StopSubAgent)
	e.POST(base+"/:id/agents/:agent_id/answer", h.AnswerSubAgent)
	e.POST(base+"/:id/agents/:agent_id/approve", h.ApproveSubAgent)
	e.DELETE(base+"/:id", h.Delete)
	e.GET(base+"/:id/messages", h.Messages)
	e.POST(base+"/:id/messages", h.Send)
	e.PATCH(base+"/:id/pending/:pid", h.EditPending)
	e.DELETE(base+"/:id/pending/:pid", h.CancelPending)
	e.POST(base+"/:id/pending/:pid/hold", h.HoldPending)
	e.DELETE(base+"/:id/pending/:pid/hold", h.ReleasePending)
	e.POST(base+"/:id/send-now", h.SendNow)
	e.POST(base+"/:id/stop-waiting", h.StopWaiting)
	e.POST(base+"/:id/stop", h.Stop)
	e.GET(base+"/:id/goal", h.GetGoal)
	e.PUT(base+"/:id/goal", h.PutGoal)
	e.DELETE(base+"/:id/goal", h.DeleteGoal)
	e.GET(base+"/:id/dock", h.GetDock)
	e.PUT(base+"/:id/dock", h.PutDock)
	e.POST(base+"/:id/goal/resume", h.ResumeGoal)
	e.GET(base+"/:id/loops", h.ListLoops)
	e.POST(base+"/:id/loops", h.StartLoop)
	e.DELETE(base+"/:id/loops", h.StopLoops)
	e.PUT(base+"/:id/loops/:loopId", h.SetLoopState)
	e.DELETE(base+"/:id/loops/:loopId", h.StopLoop)
	e.POST(base+"/:id/jobs/:job/kill", h.StopJob)
	e.POST(base+"/:id/compact", h.Compact)
	e.POST(base+"/:id/clear", h.Clear)
	e.POST(base+"/:id/addon-actions", h.AnswerAddonAction)
	e.GET(base+"/:id/events", h.Events)
}
