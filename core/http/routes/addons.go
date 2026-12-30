// SPDX-License-Identifier: MIT
package routes

import (
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/http/auth"
	endpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	httpMiddleware "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"gorm.io/gorm"
)

// RegisterAddonRoutes registers the routes over the gateway of a. The caller
// passes the instance gate (middleware.RequireAddonsFeature(a)); app.go does.
// opcache lists the queued add-on installs in /api/operations; nil (the web UI
// is off) queues them without listing them there.
func RegisterAddonRoutes(e *echo.Echo, a *application.Application, opcache *galleryop.OpCache, gate ...echo.MiddlewareFunc) {
	var queue []endpoints.Option
	if gs := a.GalleryService(); gs != nil {
		queue = append(queue, endpoints.WithOperationQueue(gs, opcache))
		// The upgrade route starts an upgrade run of one item, so a single
		// upgrade and a run of several never run beside each other.
		if up := a.AddonRunUpgrader(); up != nil {
			queue = append(queue, endpoints.WithUpgradeRuns(a.UpgradeRuns, up))
		}
	}
	registerAddonRoutes(e, a.AddonGateway(), a.AuthDB(), a.AddonOwnershipMode(), a.StudioSelectionGuard(), queue, gate...)
}

// RegisterAddonRoutesFor registers the addon routes over one gateway. A
// frontend of a distributed deployment serves exactly the routes of the owner
// over its forwarding gateway, so the routes are one list. The instance gate
// (middleware.RequireAddonsFeature) runs first and the per-user permission
// after it.
func RegisterAddonRoutesFor(e *echo.Echo, gw *gateway.Gateway, db *gorm.DB, ownership string, gate ...echo.MiddlewareFunc) {
	registerAddonRoutes(e, gw, db, ownership, nil, nil, gate...)
}

func registerAddonRoutes(e *echo.Echo, gw *gateway.Gateway, db *gorm.DB, ownership string, guard endpoints.SelectionGuard, queue []endpoints.Option, gate ...echo.MiddlewareFunc) {
	group := e.Group("/api/addons", append(gate, auth.RequireFeature(db, auth.FeatureAddons), auth.CSRFMiddleware(), endpoints.BrowserProtection())...)
	group.GET("/trusted-publishers", endpoints.ListPublishers(gw, db))
	group.POST("/trusted-publishers/preview", endpoints.PreviewPublisher(gw, db))
	group.POST("/trusted-publishers", endpoints.SavePublisher(gw, db))
	group.DELETE("/trusted-publishers/:id", endpoints.RemovePublisher(gw, db))
	mode := endpoints.WithOwnership(ownership)
	var selection []endpoints.Option
	if guard != nil {
		selection = append(selection, endpoints.WithSelectionGuard(guard))
	}
	group.POST("/dispatch", endpoints.Dispatch(gw, db, mode))
	group.POST("/relay", endpoints.Relay(gw, db, mode))
	// Proposals. Confirm is the only route that applies a stored mutation, and
	// it accepts only the proposer's browser session; no MCP tool maps to it.
	group.POST("/proposals", endpoints.Propose(gw, db, mode))
	// The caller's own pending proposals: where a tool-made proposal waits for
	// the proposer's browser session. Read-only.
	group.GET("/proposals", endpoints.ListPendingProposals(gw, db, mode))
	group.GET("/proposals/:id", endpoints.GetProposal(gw, db, mode))
	group.POST("/proposals/:id/confirm", endpoints.ConfirmProposal(gw, db, mode))
	group.POST("/proposals/:id/cancel", endpoints.CancelProposal(gw, db, mode))
	group.POST("/proposals/:id/reconcile", endpoints.ReconcileProposal(gw, db, mode))
	// Resolve is the owner's explicit recovery for an unresolved outcome. It
	// has the same confirmation-surface rules as confirm and no MCP tool.
	group.POST("/proposals/:id/resolve", endpoints.ResolveProposal(gw, db, mode))
	// The owner role lists the unresolved proposals of its resource, which
	// resolve needs, under the same confirmation-surface rules and no MCP tool.
	group.GET("/resources/:resourceId/proposals", endpoints.ListUnresolvedProposals(gw, db, mode))
	// UI-only resource management: listing, creation, whole-resource sharing,
	// rename and deletion, and the conversation selection. These are never
	// tools and no MCP tool maps to them; the mutations accept only the
	// person's own browser session.
	group.GET("/resources", endpoints.ListResources(gw, db, mode))
	group.POST("/resources", endpoints.CreateResource(gw, db, mode))
	group.GET("/resources/:resourceId/grants", endpoints.ListResourceGrants(gw, db, mode))
	group.PUT("/resources/:resourceId/grants/:userId", endpoints.SetResourceGrant(gw, db, mode))
	group.DELETE("/resources/:resourceId/grants/:userId", endpoints.RevokeResourceGrant(gw, db, mode))
	group.GET("/resources/:resourceId/users", endpoints.SearchResourceUsers(gw, db, mode))
	group.POST("/resources/:resourceId/rename", endpoints.RenameResource(gw, db, mode))
	group.POST("/resources/:resourceId/delete", endpoints.DeleteResource(gw, db, mode))
	// One data or schema change by the person's own action, with no card.
	group.POST("/resources/:resourceId/apply", endpoints.ApplyResource(gw, db, mode))
	// Undo of one change a chat made at once. The person's own browser session
	// only, so no model, agent, key or MCP session can undo anything.
	group.POST("/resources/:resourceId/changes/:changeId/undo", endpoints.UndoResourceChange(gw, db, mode))
	group.GET("/resources/:resourceId/operations/:operationId", endpoints.GetResourceOperation(gw, db, mode))
	// The resource a conversation works on. The stored reference is never a
	// credential: the owner authorizes it again on every use.
	group.GET("/conversations/:conversationId/selection/:addonId", endpoints.GetConversationSelection(gw, db, mode))
	group.PUT("/conversations/:conversationId/selection/:addonId", endpoints.PutConversationSelection(gw, db, append([]endpoints.Option{mode}, selection...)...))
	group.DELETE("/conversations/:conversationId/selection/:addonId", endpoints.DeleteConversationSelection(gw, db, mode))
	// Private file results. Both routes are reads by the requesting principal
	// only; the bytes are relayed from the owner that holds them. No MCP tool
	// maps to them in this release.
	group.GET("/artifacts/:id", endpoints.GetArtifact(gw, db, mode))
	group.GET("/artifacts/:id/download", endpoints.DownloadArtifact(gw, db, mode))
	// The Apps surface. The list, the icon and the glyph are reads for every caller with
	// the addons feature; the owner decides what each caller sees. Start and
	// stop are administrator-only lifecycle changes through the same owner and
	// operation identity as typed dispatch. No MCP tool maps to these routes
	// in this release; the admin mutation tools are a later task.
	group.GET("/apps", endpoints.ListApps(gw, db, mode))
	group.GET("/apps/:id/icon", endpoints.GetAppIcon(gw, db, mode))
	group.GET("/apps/:id/glyph", endpoints.GetAppGlyph(gw, db, mode))
	group.POST("/apps/:id/start", endpoints.StartApp(gw, db, mode))
	group.POST("/apps/:id/stop", endpoints.StopApp(gw, db, mode))
	// Data recovery: backups, an explicit restore and the purge of retained
	// data. Administrator-only, accepted only from the administrator's own
	// browser session, never a tool; the owner decides.
	group.GET("/:id/recovery", endpoints.GetRecovery(gw, db, mode))
	group.GET("/recovery/retained", endpoints.ListRetained(gw, db, mode))
	group.POST("/recovery/portable/inventory", endpoints.PortableRecovery(gw, db, "inventory", mode))
	group.POST("/recovery/portable/export", endpoints.PortableRecovery(gw, db, "export", mode))
	group.POST("/recovery/portable/preview", endpoints.PortableRecovery(gw, db, "preview", mode))
	group.POST("/recovery/portable/restore", endpoints.PortableRecovery(gw, db, "restore", mode))
	group.POST("/recovery/portable/handoff", endpoints.PortableRecovery(gw, db, "handoff", mode))
	group.POST("/:id/recovery/backup", endpoints.CreateBackup(gw, db, mode))
	group.POST("/:id/recovery/verify", endpoints.VerifyBackup(gw, db, mode))
	group.POST("/:id/recovery/restore", endpoints.RestoreBackup(gw, db, mode))
	group.POST("/:id/recovery/delete-backup", endpoints.DeleteBackup(gw, db, mode))
	group.POST("/:id/recovery/prune", endpoints.PruneBackups(gw, db, mode))
	group.POST("/:id/purge", endpoints.PurgeAddon(gw, db, mode))
	// Update detection and the explicit upgrade. The status is a read for
	// every caller with the feature (the owner redacts it for anyone who is
	// not an administrator); the check and the upgrade accept only the
	// administrator's own browser session. Never tools: no MCP tool maps to
	// them, and a status read may be exposed as a tool later.
	group.GET("/:id/update", endpoints.GetUpdate(gw, db, mode))
	group.POST("/:id/update/check", endpoints.CheckUpdate(gw, db, mode))
	// The upgrade takes the operation queue too: without it each upgrade
	// runs inline and one at a time, and "upgrade all" is refused but for
	// its first request.
	group.POST("/:id/upgrade", endpoints.UpgradeAddon(gw, db, append([]endpoints.Option{mode}, queue...)...))
	// Host access: what each add-on may ask the host to do, the deny rules and
	// the blanket approval. Reads are administrator-only; every write accepts
	// only the administrator's own browser session, and the frontend forwards
	// that decision to the owner as a signed field. Never tools: no MCP tool
	// maps to them.
	// Install from a zip file: the file is staged on the owner first. The install
	// itself is host-grants/install with sourceId local-file.
	group.POST("/files", endpoints.UploadAddonFile(gw, db, mode))
	group.POST("/files/review", endpoints.ManualFileReviewAction(gw, db, mode))
	group.GET("/files/:fileId", endpoints.GetAddonFile(gw, db, mode))
	group.DELETE("/files/:fileId", endpoints.DeleteAddonFile(gw, db, mode))
	group.GET("/host-grants", endpoints.GetHostGrants(gw, db, mode))
	group.POST("/host-grants/preview", endpoints.PreviewHostGrants(gw, db, mode))
	group.POST("/host-grants/install", endpoints.InstallWithHostGrants(gw, db, mode))
	// The install queue: the approved installs run in the background, one at a
	// time, as operations of /api/operations (cancel there). Same browser
	// session rule as host-grants/install; never a tool.
	group.POST("/host-grants/queue", endpoints.QueueWithHostGrants(gw, db, append([]endpoints.Option{mode}, queue...)...))
	group.PUT("/host-grants/blanket", endpoints.SetHostGrantsBlanket(gw, db, mode))
	group.PUT("/host-grants/deny", endpoints.SetHostGrantsDeny(gw, db, mode))
	group.PUT("/host-grants/:addonId", endpoints.EditHostGrants(gw, db, mode))
	group.DELETE("/host-grants/:addonId", endpoints.RevokeHostGrants(gw, db, mode))
	// Immutable UI code of an installed, enabled addon, by package digest. A
	// read for every caller with the feature; the owner serves only declared
	// files of the current package. No MCP tool maps to it.
	group.GET("/:id/assets/:digest/*", endpoints.GetAsset(gw, db, mode))
	registerShareRoutes(e, gw, db, mode, gate...)
}

// registerShareRoutes registers the sharing of the resource kinds that are not
// add-ons. The grants live in the add-on owner's policy store, so the routes
// sit behind the instance gate of the add-on routes. They do not need the
// add-ons feature: every call is revalidated as an account, and the policy
// checks the feature the kind names. They are never tools and no MCP tool
// maps to them; everything but the listing accepts only the owner's own
// browser session.
func registerShareRoutes(e *echo.Echo, gw *gateway.Gateway, db *gorm.DB, mode endpoints.Option, gate ...echo.MiddlewareFunc) {
	group := e.Group("/api/shares", append(gate, auth.CSRFMiddleware(), endpoints.BrowserProtection())...)
	group.GET("/:kind", endpoints.ListShares(gw, db, mode))
	group.GET("/:kind/:resourceId/grants", endpoints.ListShareGrants(gw, db, mode))
	group.PUT("/:kind/:resourceId/grants/:principal", endpoints.SetShareGrant(gw, db, mode))
	group.DELETE("/:kind/:resourceId/grants/:principal", endpoints.RevokeShareGrant(gw, db, mode))
	group.GET("/:kind/:resourceId/users", endpoints.SearchShareUsers(gw, db, mode))
}

// RegisterAddonsUnavailable answers every method on a prefix and below it with
// the typed unavailable response of an absent owner. With add-ons off, it is
// registered in place of the add-on, fine-tuning and quantization routes, so a
// client sees the same response for every path under the prefix.
func RegisterAddonsUnavailable(e *echo.Echo, prefix string) {
	h := httpMiddleware.AddonsUnavailable()
	e.Any(prefix, h)
	e.Any(prefix+"/*", h)
}
