//go:build auth

package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Every route registered by API() must either reject anonymous traffic with
// 401 or appear on the explicit public allowlist below. The test fails on
// routes that ship without an auth decision; adding a new public surface
// should be deliberate, not a side effect.
var _ = Describe("Route auth coverage", func() {
	var (
		app     *echo.Echo
		tmpdir  string
		c       context.Context
		cancel  context.CancelFunc
		appInst *application.Application
	)

	BeforeEach(func() {
		var err error
		tmpdir, err = os.MkdirTemp("", "route-coverage-")
		Expect(err).ToNot(HaveOccurred())

		modelDir := filepath.Join(tmpdir, "models")
		Expect(os.Mkdir(modelDir, 0750)).To(Succeed())
		bDir := filepath.Join(tmpdir, "backends")
		Expect(os.Mkdir(bDir, 0750)).To(Succeed())

		c, cancel = context.WithCancel(context.Background())

		systemState, err := system.GetSystemState(
			system.WithBackendPath(bDir),
			system.WithModelPath(modelDir),
		)
		Expect(err).ToNot(HaveOccurred())

		// Auth enabled, no legacy keys, no admin user pre-created. With auth
		// enabled the global middleware MUST reject anonymous API requests
		// regardless of admin presence.
		appInst, err = application.New(
			config.WithContext(c),
			config.WithSystemState(systemState),
			config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(":memory:"),
			config.WithAuthAPIKeyHMACSecret("test-secret-for-route-coverage"),
		)
		Expect(err).ToNot(HaveOccurred())

		app, err = API(appInst)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		cancel()
		Expect(os.RemoveAll(tmpdir)).To(Succeed())
	})

	It("exposes only session controls and duplex streaming for motion", func() {
		var motionRoutes []string
		for _, route := range app.Routes() {
			if strings.HasPrefix(route.Path, "/api/motion/") {
				motionRoutes = append(motionRoutes, route.Method+" "+route.Path)
			}
		}
		Expect(motionRoutes).To(ConsistOf(
			"POST /api/motion/sessions", "GET /api/motion/sessions/:id", "DELETE /api/motion/sessions/:id",
			"POST /api/motion/sessions/:id/tickets", "GET /api/motion/sessions/:id/poses",
		))
	})

	It("enforces the anonymous-access decision for every registered route", func() {
		type routePattern struct {
			method string
			path   string
		}

		// This allowlist deliberately restates the public contract instead of
		// importing the production registry, so drift in either direction fails.
		expectedPublicRoutes := map[routePattern]struct{}{
			// Discovery used before clients have credentials.
			{method: http.MethodGet, path: "/.well-known/localai.json"}:            {},
			{method: http.MethodGet, path: "/.well-known/localai-mcp-client.json"}: {},
			{method: http.MethodGet, path: "/api/instructions"}:                    {},
			{method: http.MethodGet, path: "/api/instructions/:name"}:              {},
			{method: http.MethodGet, path: "/swagger"}:                             {},
			{method: http.MethodGet, path: "/swagger/"}:                            {},
			{method: http.MethodGet, path: "/swagger/index.html"}:                  {},
			{method: http.MethodGet, path: "/swagger/*"}:                           {},

			// Orchestrator health probes.
			{method: http.MethodGet, path: "/healthz"}: {},
			{method: http.MethodGet, path: "/readyz"}:  {},

			// Authentication bootstrap endpoints only; authenticated account and
			// admin operations under /api/auth/ remain protected.
			{method: http.MethodGet, path: "/api/auth/status"}:          {},
			{method: http.MethodPost, path: "/api/auth/token-login"}:    {},
			{method: http.MethodPost, path: "/api/auth/register"}:       {},
			{method: http.MethodPost, path: "/api/auth/login"}:          {},
			{method: http.MethodGet, path: "/api/auth/github/login"}:    {},
			{method: http.MethodGet, path: "/api/auth/github/callback"}: {},
			{method: http.MethodGet, path: "/api/auth/oidc/login"}:      {},
			{method: http.MethodGet, path: "/api/auth/oidc/callback"}:   {},

			// Password reset is for a user who cannot sign in. The request
			// answers the same way for every email, and the reset itself needs
			// the single-use token from the email.
			{method: http.MethodPost, path: "/api/auth/forgot-password"}: {},
			{method: http.MethodPost, path: "/api/auth/reset-password"}:  {},

			// A paired client redeems its one-time pairing code here. It has no
			// credential yet. The handler limits tries by address, and answers
			// every wrong code the same way.
			{method: http.MethodPost, path: "/api/client/pair"}: {},

			// The hook of an event trigger. The caller is a service with no
			// session; the handler checks the secret of the trigger and
			// answers every failure with the same 404.
			{method: http.MethodPost, path: "/api/chats/triggers/:id/hook"}: {},

			// The scripts that join a worker answer only for a valid join token in
			// the query (the token is the credential, and serving does not spend
			// it); every other request gets 404, never 401.
			{method: http.MethodGet, path: "/join.sh"}:   {},
			{method: http.MethodGet, path: "/join.ps1"}:  {},
			{method: http.MethodGet, path: "/join.yaml"}: {},

			// SPA shell and client-side navigation before login.
			{method: http.MethodGet, path: "/"}:             {},
			{method: http.MethodHead, path: "/"}:            {},
			{method: http.MethodGet, path: "/app"}:          {},
			{method: http.MethodGet, path: "/app/*"}:        {},
			{method: http.MethodGet, path: "/browse"}:       {},
			{method: http.MethodGet, path: "/browse/*"}:     {},
			{method: http.MethodGet, path: "/login"}:        {},
			{method: http.MethodGet, path: "/invite/:code"}: {},

			// Static assets needed to render the pre-authentication UI.
			{method: http.MethodGet, path: "/favicon.svg"}: {},
			{method: http.MethodGet, path: "/assets/*"}:    {},
			{method: http.MethodGet, path: "/locales/*"}:   {},
			{method: http.MethodGet, path: "/static/*"}:    {},

			// Branding reads used by the login screen. Branding mutations are
			// intentionally absent and must receive 401.
			{method: http.MethodGet, path: "/api/branding"}:         {},
			{method: http.MethodGet, path: "/branding/asset/:kind"}: {},
		}

		// Concretize a route pattern into a URL suitable for httptest.
		// Echo path params come back as ":name" and wildcards as "*".
		concretize := func(pattern string) string {
			parts := strings.Split(pattern, "/")
			for i, p := range parts {
				if strings.HasPrefix(p, ":") {
					parts[i] = "test"
				} else if p == "*" {
					parts[i] = "test"
				}
			}
			return strings.Join(parts, "/")
		}

		isAllowlisted := func(method, path string) bool {
			_, ok := expectedPublicRoutes[routePattern{method: method, path: path}]
			if ok {
				return true
			}

			// CORS preflight: OPTIONS requests are exempt from auth on every
			// path (publicRouteRegistry, #4576) — a preflight cannot carry
			// credentials, and the CORS middleware answers it without granting
			// any API access. Echo may register such routes explicitly (e.g.
			// /api/cors-proxy's preflight handler).
			return method == http.MethodOptions
		}

		leaks := []string{}
		blockedPublicRoutes := []string{}
		seen := map[string]bool{}
		for _, r := range app.Routes() {
			// Echo registers automatic HEAD routes for GETs; auth check is
			// identical, so dedupe.
			key := r.Method + " " + r.Path
			if seen[key] {
				continue
			}
			seen[key] = true

			req := httptest.NewRequest(r.Method, concretize(r.Path), nil)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			if isAllowlisted(r.Method, r.Path) {
				if rec.Code == http.StatusUnauthorized {
					blockedPublicRoutes = append(blockedPublicRoutes, "  "+r.Method+" "+r.Path)
				}
				continue
			}

			if rec.Code == http.StatusUnauthorized {
				continue
			}

			leaks = append(leaks, "  "+r.Method+" "+r.Path+
				" → "+http.StatusText(rec.Code)+
				" (got "+strconv.Itoa(rec.Code)+")")
		}

		if len(leaks) > 0 || len(blockedPublicRoutes) > 0 {
			Fail("Routes reachable without authentication:\n" +
				strings.Join(leaks, "\n") +
				"\n\nPublic routes unexpectedly requiring authentication:\n" +
				strings.Join(blockedPublicRoutes, "\n") +
				"\n\nIf a route is intentionally public, add its exact method and Echo " +
				"pattern to expectedPublicRoutes in core/http/route_coverage_test.go " +
				"with a justification comment. Otherwise, keep it behind the " +
				"global auth middleware or RequireAdmin / RequireFeature.")
		}
	})

	// The route that a worker dials to open its tunnel is registered on every
	// replica, also when the deployment is not distributed. The generic walk
	// above covers it, but only while it exists. This keeps its removal from
	// passing unseen, and checks that a dial with no credential gets 401 and not
	// the 503 of a frontend with no registry.
	It("registers the worker tunnel route and refuses an anonymous dial", func() {
		found := false
		for _, r := range app.Routes() {
			if r.Method == http.MethodGet && r.Path == tunnel.ConnectPath {
				found = true
			}
		}
		Expect(found).To(BeTrue(), "GET %s is not registered", tunnel.ConnectPath)

		req := httptest.NewRequest(http.MethodGet, tunnel.ConnectPath, nil)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})

	// The admin routes of the cluster sit under /api/cluster/, next to the two
	// routes that skip the global authentication. The prefix must not be public:
	// an anonymous caller gets 401 on each of them, also on a frontend that is not
	// distributed, and they exist whatever the mode.
	It("registers the admin routes of the cluster and refuses an anonymous caller", func() {
		want := map[string]bool{
			http.MethodGet + " /api/cluster/settings":           false,
			http.MethodPut + " /api/cluster/settings":           false,
			http.MethodPost + " /api/cluster/join-tokens":       false,
			http.MethodGet + " /api/cluster/join-tokens":        false,
			http.MethodDelete + " /api/cluster/join-tokens/:id": false,
		}
		for _, r := range app.Routes() {
			if _, ok := want[r.Method+" "+r.Path]; ok {
				want[r.Method+" "+r.Path] = true
			}
		}
		for route, found := range want {
			Expect(found).To(BeTrue(), "%s is not registered", route)
			method, path, _ := strings.Cut(route, " ")
			req := httptest.NewRequest(method, path, strings.NewReader(`{"target":"tunnel"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusUnauthorized), route)
		}
	})
})
