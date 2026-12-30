// SPDX-License-Identifier: MIT
package routes

import (
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
)

// RegisterFeatureRoutes serves GET /api/features, the switches the UI reads.
// Fine-tuning and quantization are add-ons, so they follow the add-on gate and
// have no switch of their own. addon_navigation is the layout (new or legacy)
// and is not a substitute for addons. worker_pool is --accept-workers on a
// single machine (workers join with a join token, no PostgreSQL), true as well
// when the auto mode can start the pool; it is false in distributed mode, which
// has its own worker pages.
func RegisterFeatureRoutes(router *echo.Echo, appConfig *config.ApplicationConfig, app *application.Application) {
	router.GET("/api/features", func(c echo.Context) error {
		addons := app.AddonsFeature(c.Request().Context())
		// addons_enabled is the instance switch alone. With addons false, true
		// there means the owner does not answer right now, not that it is off.
		// model_exports is false only when this instance does not see the
		// owner's models path; an unknown check leaves it true.
		// notifications is the bell: the notification center runs with the chats
		// on or off, so the UI shows the inbox whenever it exists.
		// The chats keys say what runs on this server, not what a user may use:
		// the permissions of a user come from /api/auth/me. A part that was
		// switched off, or that failed to start, reads false. p2p is the P2P
		// mode in effect (connect or share); the UI shows Swarm, P2P with it,
		// on a single server too.
		chats := app.StudioService() != nil
		poolState, poolReason := app.WorkerPoolStatus()
		return c.JSON(200, map[string]any{
			"chats":          chats,
			"notifications":  app.Notifier() != nil,
			"agents":         chats,
			"triggers":       chats && app.StudioTriggers() != nil,
			"connectors":     chats && app.StudioConnectors() != nil,
			"agent_jobs":     chats && app.StudioJobs() != nil,
			"collections":    appConfig.Collections.Enabled,
			"mcp":            !appConfig.DisableMCP,
			"addons":         addons,
			"addons_enabled": app.AddonsEnabled(),
			"fine_tuning":    addons,
			"quantization":   addons,
			"model_exports":  addons && app.ModelExportsAllowed(c.Request().Context()),
			"distributed":    appConfig.Distributed.Enabled,
			"worker_pool":    appConfig.WorkerPoolEnabled(),
			// worker_pool_state is on (built at start), auto (built at the
			// first call that needs it) or off. The reason is a short string
			// for the UI, set when the pool is off for a cause, and when the
			// last start of an auto pool failed.
			"worker_pool_state":  poolState,
			"worker_pool_reason": poolReason,
			"p2p":                app.P2PEnabled(),
			"replication":        app.Replication() != nil,
			"backend_install":    !appConfig.DisableBackendInstall,
			"localai_assistant":  !appConfig.DisableChatsLocalAIAdmin && app.LocalAIAssistant() != nil,
			"addon_navigation":   !appConfig.LegacyNavigation,
			// The server's default for offers from the assistant; a user's own
			// choice in user.json wins.
			"chats_suggestions": chats && !appConfig.DisableChatSuggestions,
		})
	})
}
