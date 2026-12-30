package http

import (
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/http/auth"
	clusterep "github.com/mudler/LocalAI/core/http/endpoints/cluster"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	httpMiddleware "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/instancejoin"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/mudler/xlog"
)

// registerNodeRoutes mounts the routes of the workers: distributed mode, the
// worker pool (pool is not nil), or the answers of an instance with no workers.
func registerNodeRoutes(e *echo.Echo, app *application.Application, adminMiddleware echo.MiddlewareFunc, opcache *galleryop.OpCache, pool *application.WorkerPool) {
	distCfg := app.ApplicationConfig().Distributed
	var registry *nodes.NodeRegistry
	var remoteUnloader nodes.NodeCommandSender
	var workerHTTPDial nodes.WorkerNetDialerFor
	var tunnels *tunnel.Registry
	var registerOpts []localai.RegisterOption
	if d := app.Distributed(); d != nil {
		registry = d.Registry
		workerHTTPDial = d.WorkerHTTPDial
		tunnels = d.Tunnels
		registerOpts = append(registerOpts, localai.WithTunnelDisconnector(d))
		registerOpts = append(registerOpts, localai.WithNATSHandover(d.NATS))
		// A worker may register with a join token, and gets the data plane
		// token in the answer, so it never needs the registration token.
		registerOpts = append(registerOpts, localai.WithJoinTokens(d.JoinTokens, d.JoinLimiter))
		registerOpts = append(registerOpts, localai.WithWorkerToken(distCfg.WorkerAuthToken()))
		// Without accounts nothing else stands between the network and the
		// workers, so a registration must carry a secret.
		if app.ApplicationConfig().WorkerRegistrationNeedsSecret() {
			registerOpts = append(registerOpts, localai.WithRegistrationSecret())
		}
		// A worker that joined with a worker invite registers over P2P with
		// its peer ID, and opens its tunnel there.
		registerOpts = append(registerOpts, localai.WithWorkerPeers(app))
		// Backend nodes learn the model-split workers attached to them.
		registerOpts = append(registerOpts, localai.WithSplitNodes(app))
		// The storage reclaim of a worker asks about its staged models.
		registerOpts = append(registerOpts, localai.WithStagedModels(app))
		registerOpts = append(registerOpts, localai.WithNodeStorage(app.NodeStorage()))
		// The node list shows the route state the health monitor judges by.
		if d.Health != nil {
			registerOpts = append(registerOpts, localai.WithRouteStates(d.Health.RouteJudge()))
		}
		p2pTunnels := clusterep.P2PTunnelServer{Registry: d.Registry, Tunnels: d.Tunnels}
		app.ServeP2PTunnels(p2pTunnels.ServeConn)
		if d.Router != nil {
			remoteUnloader = d.Router.Unloader()
		}
	} else if p := pool; p != nil {
		// The worker pool of a single-machine instance. Its workers hold a
		// tunnel, so there is no NATS handover, and P2P workers are not wired
		// to it.
		registry = p.Registry
		workerHTTPDial = p.WorkerHTTPDial
		tunnels = p.Tunnels
		remoteUnloader = p.Router.Unloader()
		registerOpts = append(registerOpts,
			localai.WithTunnelDisconnector(p),
			localai.WithJoinTokens(p.JoinTokens, p.JoinLimiter),
			localai.WithWorkerToken(distCfg.WorkerAuthToken()),
			// On a pool a registration always proves who the worker is, with
			// or without accounts: there is no open registration to keep.
			localai.WithRegistrationSecret(),
			localai.WithStagedModels(app),
			localai.WithNodeStorage(app.NodeStorage()),
			localai.WithRouteStates(p.Health.RouteJudge()),
			// Another LocalAI instance may join as a worker with a share
			// link. Refuse this instance itself and the instance that this
			// one joined: the two would serve each other in a loop.
			localai.WithLoopGuard(func(labels map[string]string) error {
				return app.InstanceJoin().RefuseWorker(labels[instancejoin.LabelInstance])
			}),
		)
	}
	natsCfg := distCfg.NatsAuthConfig()
	routes.RegisterNodeSelfServiceRoutes(e, registry, distCfg.RegistrationToken, distCfg.AutoApproveNodes, app.AuthDB(), app.ApplicationConfig().Auth.APIKeyHMACSecret, natsCfg, registerOpts...)
	// The central store of the prompt cache cluster copy. The routes answer
	// that the copy is off on a server without one, such as a worker pool.
	routes.RegisterNodePromptCacheRoutes(e, registry, app.PromptCacheStore, registerOpts...)
	var (
		instances *cluster.Registry
		onPeer    func(string, *tunnel.Session)
	)
	if d := app.Distributed(); d != nil {
		instances = d.Instances
		onPeer = d.PeerSessions.Accept
	}
	routes.RegisterClusterRoutes(e, registry, tunnels, instances, onPeer)
	var clusterAdmin routes.ClusterAdmin
	if d := app.Distributed(); d != nil {
		clusterAdmin = routes.ClusterAdmin{Settings: d.Settings, NATS: d.NATS, State: d.NATS, JoinTokens: d.JoinTokens}
	} else if p := pool; p != nil {
		clusterAdmin = routes.ClusterAdmin{Settings: p.Settings, JoinTokens: p.JoinTokens, ShareLink: shareLinkOf(app)}
		// Without accounts every caller is an administrator, so only a caller
		// on this machine may make a join token.
		if app.ApplicationConfig().WorkerAdmissionNeedsLocalOperator() {
			clusterAdmin.MintGuard = httpMiddleware.RequireLocalOperator(routes.LocalOperatorJoinTokenMessage(app.ApplicationConfig().APIAddress))
		}
	}
	routes.RegisterClusterAdminRoutes(e, adminMiddleware, clusterAdmin)
	if d := app.Distributed(); d != nil {
		routes.RegisterJoinScriptRoutes(e, d.JoinTokens, d.JoinLimiter)
	} else if p := pool; p != nil {
		routes.RegisterJoinScriptRoutes(e, p.JoinTokens, p.JoinLimiter)
	} else {
		routes.RegisterJoinScriptRoutes(e, nil, nil)
	}
	routes.RegisterNodeAdminRoutes(e, registry, remoteUnloader, app.GalleryService(), opcache, app.ApplicationConfig(), adminMiddleware, app.AuthDB(), app.ApplicationConfig().Auth.APIKeyHMACSecret, app.ApplicationConfig().Distributed.WorkerAuthToken(), natsCfg, workerHTTPDial, app.UpgradeChecker(), registerOpts...)
}

// registerInstanceJoinRoutes mounts the routes of the join of this instance
// to another one (Join another instance). With authentication off, only a
// caller on this machine may read a link or change the join, as only such a
// caller may make a join token on a worker pool.
func registerInstanceJoinRoutes(e *echo.Echo, app *application.Application, adminMiddleware echo.MiddlewareFunc) {
	r := routes.InstanceJoinRoutes{NodeName: func() string {
		name, _ := os.Hostname()
		return name
	}}
	// A nil *Manager in the interface would not be nil: keep the interface
	// empty on an instance that cannot join.
	if j := app.InstanceJoin(); j != nil {
		r.Joiner = j
	}
	if !app.ApplicationConfig().Auth.Enabled {
		r.LocalOnly = httpMiddleware.RequireLocalOperator(routes.LocalOperatorInstanceJoinMessage(app.ApplicationConfig().APIAddress))
	}
	routes.RegisterInstanceJoinRoutes(e, adminMiddleware, r)
}

// shareLinkOf writes the share link of a join token of the worker pool: what
// another LocalAI instance pastes to join this one as a worker. It is nil on
// an instance that has no identity, which writes no link.
func shareLinkOf(app *application.Application) localai.ShareLinkFunc {
	self := app.InstanceIdentity()
	if self == "" {
		return nil
	}
	name, _ := os.Hostname()
	if len(name) > 64 {
		name = name[:64]
	}
	return func(baseURL, token string, expires time.Time) string {
		return instancejoin.Link{
			URL:      strings.TrimRight(baseURL, "/"),
			Token:    token,
			Expires:  expires,
			Instance: self,
			Name:     name,
		}.String()
	}
}

// registerLazyWorkerRoutes mounts the routes of the workers for an instance
// whose worker pool is built at the first call that needs it (the auto mode).
//
// The routes of a pool hold the registry and the join tokens, which do not
// exist yet, and the build creates files. So the routes that need the pool
// are mounted as a gate: the first call builds the pool, then the gate hands
// the request to the routes of the pool, which are registered on a second
// router once, with the same handlers and middleware that a pool built at
// start has. The request keeps its context, so the authentication that ran
// before the gate holds. The routes that need no pool answer as they do on an
// instance with no workers.
func registerLazyWorkerRoutes(e *echo.Echo, app *application.Application, adminMiddleware echo.MiddlewareFunc, opcache *galleryop.OpCache) {
	var (
		once  sync.Once
		inner *echo.Echo
	)
	// poolRouter returns the router with the routes of the pool, which it
	// builds with the pool.
	poolRouter := func(pool *application.WorkerPool) *echo.Echo {
		once.Do(func() {
			inner = echo.New()
			registerNodeRoutes(inner, app, adminMiddleware, opcache, pool)
		})
		return inner
	}
	// gate builds the pool when it is not built, and serves the request with
	// the route of the pool. With build false it answers notBuilt when there
	// is no pool: a call that cannot depend on a pool must not make one.
	gate := func(build bool, notBuilt echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			pool := app.Workers()
			if pool == nil {
				if !build {
					return notBuilt(c)
				}
				var err error
				if pool, err = app.EnsureWorkers(); err != nil {
					xlog.Warn("The worker pool did not start", "error", err)
					return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "the worker pool did not start; see the server log"})
				}
			}
			req := c.Request()
			poolRouter(pool).Router().Find(req.Method, echo.GetPath(req), c)
			return c.Handler()(c)
		}
	}
	// The UI reads the workers list on every page to learn what the server is.
	// A pool that was never built has no worker, so a read of the node API is
	// answered by the routes of an empty registry that lives in memory, which
	// gives the same shapes and creates no file. A call that changes anything
	// builds the pool.
	var (
		shadowOnce   sync.Once
		shadow       *echo.Echo
		shadowFailed bool
	)
	nodeAdmin := func(c echo.Context) error {
		req := c.Request()
		if app.Workers() == nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			shadowOnce.Do(func() {
				db, err := auth.OpenSQLiteFile(":memory:")
				if err != nil {
					shadowFailed = true
					return
				}
				registry, err := nodes.NewNodeRegistry(db)
				if err != nil {
					shadowFailed = true
					return
				}
				shadow = echo.New()
				cfg := app.ApplicationConfig()
				routes.RegisterNodeAdminRoutes(shadow, registry, nil, app.GalleryService(), opcache, cfg, adminMiddleware, app.AuthDB(), cfg.Auth.APIKeyHMACSecret, "", natsauth.Config{}, nil, app.UpgradeChecker())
			})
			if !shadowFailed {
				shadow.Router().Find(req.Method, echo.GetPath(req), c)
				return c.Handler()(c)
			}
		}
		return gate(true, nil)(c)
	}
	notFound := func(c echo.Context) error {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "not found"})
	}
	unavailable := localai.UnavailableClusterEndpoint()

	// A worker registers, and then calls these routes with its own credential.
	e.Any("/api/node/*", gate(true, nil))
	// The workers list and the node management API, for an administrator.
	// With authentication off, the approval of a worker is for this machine
	// only, and the check runs before the gate: a caller that is refused must
	// not make the pool.
	cfg := app.ApplicationConfig()
	if cfg.WorkerAdmissionNeedsLocalOperator() {
		e.POST("/api/nodes/:id/approve", nodeAdmin, adminMiddleware, httpMiddleware.RequireLocalOperator(routes.LocalOperatorApproveMessage(cfg.APIAddress)))
	}
	e.Any("/api/nodes", nodeAdmin, adminMiddleware)
	e.Any("/api/nodes/*", nodeAdmin, adminMiddleware)
	// The join tokens. The same rule holds for making one.
	mintMw := []echo.MiddlewareFunc{adminMiddleware}
	if cfg.WorkerAdmissionNeedsLocalOperator() {
		mintMw = append(mintMw, httpMiddleware.RequireLocalOperator(routes.LocalOperatorJoinTokenMessage(cfg.APIAddress)))
	}
	e.POST(routes.ClusterJoinTokensPath, gate(true, nil), mintMw...)
	e.GET(routes.ClusterJoinTokensPath, gate(true, nil), adminMiddleware)
	e.DELETE(routes.ClusterJoinTokensPath+"/:id", gate(true, nil), adminMiddleware)
	// The tunnel of a worker.
	e.GET(tunnel.ConnectPath, gate(true, nil))
	// A pool has no peer link and no cluster settings.
	e.GET(tunnel.PeerPath, clusterep.PeerHandler((*cluster.Registry)(nil), nil))
	e.GET(routes.ClusterSettingsPath, unavailable, adminMiddleware)
	e.PUT(routes.ClusterSettingsPath, unavailable, adminMiddleware)
	// The join scripts answer for a valid token, and no token exists before
	// the pool does.
	for _, path := range []string{localai.JoinShellPath, localai.JoinPowerShellPath, localai.JoinKubernetesPath} {
		e.GET(path, gate(false, notFound))
	}
}
