package routes

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/application"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
)

// RegisterP2PRoutes registers the admin routes of the P2P layer and hands the
// application the handlers it serves over P2P: e itself, which only paired
// peers reach, and a handler of its own for the routes that exist over P2P
// alone: POST /api/p2p/redeem, the one route an unpaired peer may call, and
// GET /api/p2p/routes and POST /api/p2p/device/session, for paired devices.
// None is registered on e, so the normal HTTP listener answers 404 for them.
func RegisterP2PRoutes(e *echo.Echo, app *application.Application, adminMw echo.MiddlewareFunc) {
	svc := app.P2P()
	registerP2PAdminRoutes(e, svc, adminMw)
	registerP2PUserRoutes(e, app.P2PUsers())
	registerP2PSplitRoutes(e, app.P2PSplit(), adminMw)
	groups := app.P2PGroups()
	registerP2PGroupRoutes(e, groups, adminMw)
	registerP2PShareRoutes(e, app.P2PShares(), adminMw)

	registerP2PAgentChatRoutes(e, app.P2PAgentChat(), adminMw)
	app.ServeP2PHTTP(e, P2POnlyHandler(svc, app.P2PUsers(), groups))
}

func registerP2PAdminRoutes(e *echo.Echo, svc p2papi.Service, adminMw echo.MiddlewareFunc) {
	e.GET("/api/p2p/lan", p2papi.LANEndpoint(svc), adminMw)
	e.POST("/api/p2p/lan/decision", p2papi.DecideLANEndpoint(svc), adminMw)
	e.GET("/api/p2p/status", p2papi.StatusEndpoint(svc), adminMw)
	e.POST("/api/p2p/invites", p2papi.MintInviteEndpoint(svc), adminMw)
	e.GET("/api/p2p/invites", p2papi.ListInvitesEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/invites/:id", p2papi.CancelInviteEndpoint(svc), adminMw)
	e.GET("/api/p2p/devices", p2papi.ListDevicesEndpoint(svc), adminMw)
	e.PATCH("/api/p2p/devices/:id", p2papi.RenameDeviceEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/devices/:id", p2papi.RevokeDeviceEndpoint(svc), adminMw)
	e.GET("/api/p2p/relays", p2papi.ListRelaysEndpoint(svc), adminMw)
	e.POST("/api/p2p/relays", p2papi.AddRelayEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/relays/:id", p2papi.RemoveRelayEndpoint(svc), adminMw)
	e.POST("/api/p2p/relays/:id/check", p2papi.CheckRelayEndpoint(svc), adminMw)
	e.POST("/api/p2p/relays/:id/sync", p2papi.SyncRelayEndpoint(svc), adminMw)
	e.POST("/api/p2p/relays/:id/claim", p2papi.ClaimRelayEndpoint(svc), adminMw)
	e.GET("/api/p2p/relays/:id/limits", p2papi.RelayLimitsEndpoint(svc), adminMw)
	e.PUT("/api/p2p/relays/:id/limits", p2papi.SetRelayLimitsEndpoint(svc), adminMw)
	e.POST("/api/p2p/identity/regenerate", p2papi.RegenerateIdentityEndpoint(svc), adminMw)
	e.GET("/api/p2p/user-pairing", p2papi.UserPairingEndpoint(svc), adminMw)
	e.PUT("/api/p2p/user-pairing", p2papi.SetUserPairingEndpoint(svc), adminMw)
}

// registerP2PUserRoutes registers the routes of a user who pairs their own
// devices. They are the only P2P routes without the admin middleware: the
// route feature registry gives each one the feature p2p_pair, and no client
// feature, so a client key is refused.
func registerP2PUserRoutes(e *echo.Echo, svc p2papi.UserService) {
	e.GET("/api/p2p/me", p2papi.MyPairingEndpoint(svc))
	e.POST("/api/p2p/me/invites", p2papi.MintMyInviteEndpoint(svc))
	e.GET("/api/p2p/me/invites", p2papi.ListMyInvitesEndpoint(svc))
	e.DELETE("/api/p2p/me/invites/:id", p2papi.CancelMyInviteEndpoint(svc))
	e.GET("/api/p2p/me/devices", p2papi.ListMyDevicesEndpoint(svc))
	e.PATCH("/api/p2p/me/devices/:id", p2papi.RenameMyDeviceEndpoint(svc))
	e.DELETE("/api/p2p/me/devices/:id", p2papi.RevokeMyDeviceEndpoint(svc))
}

func registerP2PSplitRoutes(e *echo.Echo, svc p2papi.SplitService, adminMw echo.MiddlewareFunc) {
	e.GET("/api/p2p/split-workers", p2papi.ListSplitWorkersEndpoint(svc), adminMw)
	e.PATCH("/api/p2p/split-workers/:id", p2papi.SetSplitWorkerEndpoint(svc), adminMw)
}

// registerP2PGroupRoutes registers the sharing groups, for administrators. The
// matrix route comes first so that "matrix" is no group ID.
func registerP2PGroupRoutes(e *echo.Echo, svc p2papi.GroupService, adminMw echo.MiddlewareFunc) {
	e.GET("/api/p2p/groups", p2papi.ListGroupsEndpoint(svc), adminMw)
	e.POST("/api/p2p/groups", p2papi.CreateGroupEndpoint(svc), adminMw)
	e.GET("/api/p2p/groups/matrix", p2papi.GroupMatrixEndpoint(svc), adminMw)
	e.GET("/api/p2p/groups/:id", p2papi.GetGroupEndpoint(svc), adminMw)
	e.PATCH("/api/p2p/groups/:id", p2papi.UpdateGroupEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/groups/:id", p2papi.DeleteGroupEndpoint(svc), adminMw)
	e.PUT("/api/p2p/groups/:id/shares", p2papi.SetGroupSharesEndpoint(svc), adminMw)
	e.POST("/api/p2p/groups/:id/shares", p2papi.AssignGroupShareEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/groups/:id/shares", p2papi.UnassignGroupShareEndpoint(svc), adminMw)
}

// registerP2PShareRoutes registers the sharing center: what this instance
// shares (any kind), what its paired peers share with it, the pulls of the
// folders and collections it mounts, and the leases of lent workers.
func registerP2PShareRoutes(e *echo.Echo, svc p2papi.ShareService, adminMw echo.MiddlewareFunc) {
	e.GET("/api/p2p/shares", p2papi.ListSharesEndpoint(svc), adminMw)
	e.POST("/api/p2p/shares", p2papi.CreateShareEndpoint(svc), adminMw)
	e.GET("/api/p2p/shares/resources", p2papi.ShareResourcesEndpoint(svc), adminMw)
	e.PATCH("/api/p2p/shares/:id", p2papi.UpdateShareEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/shares/:id", p2papi.DeleteShareEndpoint(svc), adminMw)
	e.GET("/api/p2p/shared-with-me", p2papi.SharedWithMeEndpoint(svc), adminMw)
	e.POST("/api/p2p/shares/remote/mounts", p2papi.MountRemoteEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/shares/remote/mounts/:peer/:share", p2papi.UnmountRemoteEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/shares/remote/mounts/:peer/:share/cache", p2papi.PurgeCacheEndpoint(svc), adminMw)
	e.GET("/api/p2p/leases", p2papi.ListLeasesEndpoint(svc), adminMw)
	e.POST("/api/p2p/leases/:id", p2papi.DecideLeaseEndpoint(svc), adminMw)
	e.POST("/api/p2p/shared-with-me/borrow", p2papi.BorrowEndpoint(svc), adminMw)
	e.DELETE("/api/p2p/shared-with-me/borrow/:peer/:share", p2papi.UnborrowEndpoint(svc), adminMw)
}

// P2POnlyHandler serves POST /api/p2p/redeem, GET /api/p2p/routes and POST
// /api/p2p/device/session for requests that arrived over P2P. It has no
// session, CSRF or API key middleware: a redeeming caller has no account yet,
// a device asking for routes may have none, a device signing in proves itself
// with its credential, and the connection already authenticated its peer ID.
// The application lets only paired peers reach the routes and session routes.
func P2POnlyHandler(svc p2papi.Service, users p2papi.UserService, groups p2papi.GroupService) http.Handler {
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.POST("/api/p2p/redeem", p2papi.RedeemEndpoint(svc))
	e.GET("/api/p2p/routes", p2papi.RoutesEndpoint(svc))
	e.POST("/api/p2p/device/session", p2papi.DeviceSessionEndpoint(users))
	e.GET("/api/p2p/groups/shares", p2papi.MyGroupSharesEndpoint(groups))
	return e
}
