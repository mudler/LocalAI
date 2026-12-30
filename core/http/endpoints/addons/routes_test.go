// SPDX-License-Identifier: MIT
//go:build auth

package addons_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	endpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const routeSecret = "addon-route-secret"

var _ = Describe("registered addon routes with real authentication", func() {
	var (
		e    *echo.Echo
		app  *application.Application
		keys map[string]string
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		app, err = application.New(config.WithContext(ctx), config.WithSystemState(state), config.WithAuthEnabled(true), config.WithAuthDatabaseURL(":memory:"), config.WithAuthAPIKeyHMACSecret(routeSecret))
		Expect(err).NotTo(HaveOccurred())
		gdb := app.AuthDB()
		keys = map[string]string{}
		for id, role := range map[string]string{"admin": auth.RoleAdmin, "plain": auth.RoleUser, "granted": auth.RoleUser} {
			Expect(gdb.Create(&auth.User{ID: id, Email: id + "@example.test", Name: id, Provider: auth.ProviderLocal, Role: role, Status: auth.StatusActive}).Error).To(Succeed())
			token, _, err := auth.CreateAPIKey(gdb, id, "test", role, routeSecret, nil)
			Expect(err).NotTo(HaveOccurred())
			keys[id] = token
		}
		Expect(gdb.Create(&auth.UserPermission{ID: uuid.NewString(), UserID: "granted", Permissions: auth.PermissionMap{auth.FeatureAddons: true}}).Error).To(Succeed())
		e = echo.New()
		e.Use(auth.Middleware(gdb, app.ApplicationConfig()))
		routes.RegisterAddonRoutes(e, app, nil)
		// The reminder routes have registry rows as well as their own gate.
		routes.RegisterAddonReminderRoutes(e, endpoints.ReminderDeps{}, gdb, auth.AddonModeNamedUser)
		routes.RegisterAddonPlaceRoutes(e, endpoints.PlaceDeps{}, gdb, auth.AddonModeNamedUser)
	})
	call := func(path, action string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		body := `{"addonId":"sample","operationId":"op","generation":1,"action":"` + action + `","arguments":{}}`
		if path == "/api/addons/relay" {
			body = `{"request":{"addonId":"sample","operationId":"op","generation":1,"action":"operation-status","arguments":{}},"kind":"status"}`
		}
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		mutate(r)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	bearer := func(id string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+keys[id]) }
	}
	forged := func(r *http.Request) {
		for _, h := range []string{"X-Forwarded-Actor", "X-Addon-Actor", "X-Forwarded-User", "X-Addon-Peer", "X-Remote-User"} {
			r.Header.Set(h, "admin")
		}
	}
	// The test application has no addon gateway: a request that clears every
	// gate reaches the handler and reports the addons as unavailable.
	const reached = http.StatusServiceUnavailable

	It("rejects anonymous callers and forged forwarding headers", func() {
		for _, path := range []string{"/api/addons/dispatch", "/api/addons/relay"} {
			Expect(call(path, "read", forged).Code).To(Equal(http.StatusUnauthorized), path)
		}
		w := call("/api/addons/dispatch", "enable", func(r *http.Request) { forged(r); bearer("plain")(r) })
		Expect(w.Code).To(Equal(http.StatusForbidden))
	})
	It("gates the feature and then administration for named keys", func() {
		for _, path := range []string{"/api/addons/dispatch", "/api/addons/relay"} {
			Expect(call(path, "read", bearer("plain")).Code).To(Equal(http.StatusForbidden), "feature gate "+path)
			Expect(call(path, "read", bearer("granted")).Code).To(Equal(reached), path)
		}
		Expect(call("/api/addons/dispatch", "enable", bearer("granted")).Code).To(Equal(http.StatusForbidden))
		for _, path := range []string{"/api/addons/dispatch", "/api/addons/relay"} {
			Expect(call(path, "enable", bearer("admin")).Code).To(Equal(reached), path)
		}
		Expect(call("/api/addons/dispatch", "enable", func(r *http.Request) { forged(r); bearer("admin")(r) }).Code).To(Equal(reached))
	})
	It("requires same-origin browser requests for cookie mutations", func() {
		session, err := auth.CreateSession(app.AuthDB(), "admin", routeSecret)
		Expect(err).NotTo(HaveOccurred())
		browser := func(site string) func(*http.Request) {
			return func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: "session", Value: session})
				if site != "" {
					r.Header.Set("Sec-Fetch-Site", site)
				}
			}
		}
		for _, site := range []string{"cross-site", "same-site", "none", ""} {
			// CSRF protection answers 400 or 403; either way the handler is not reached.
			Expect(call("/api/addons/dispatch", "enable", browser(site)).Code).To(BeElementOf(http.StatusBadRequest, http.StatusForbidden), "Sec-Fetch-Site "+site)
		}
		Expect(call("/api/addons/dispatch", "enable", browser("same-origin")).Code).To(Equal(reached))
		// Bearer credentials are not ambient browser authority.
		Expect(call("/api/addons/dispatch", "enable", func(r *http.Request) { bearer("admin")(r); r.Header.Set("Sec-Fetch-Site", "cross-site") }).Code).To(Equal(reached))
	})
	It("registers only the dispatch, relay and proposal mutations", func() {
		got := map[string]bool{}
		for _, r := range e.Routes() {
			if strings.HasPrefix(r.Path, "/api/addons") && r.Method == http.MethodPost {
				got[r.Method+" "+r.Path] = true
			}
		}
		Expect(got).To(Equal(map[string]bool{
			"POST /api/addons/dispatch":                true,
			"POST /api/addons/relay":                   true,
			"POST /api/addons/proposals":               true,
			"POST /api/addons/proposals/:id/confirm":   true,
			"POST /api/addons/proposals/:id/cancel":    true,
			"POST /api/addons/proposals/:id/reconcile": true,
			"POST /api/addons/proposals/:id/resolve":   true,
			"POST /api/addons/apps/:id/start":          true,
			"POST /api/addons/apps/:id/stop":           true,
			// A test message to the caller: a browser session only.
			"POST /api/addons/:id/reminders/:resource/test": true,
			// The same for a place of the person.
			"POST /api/addons/:id/places/test": true,
			// The UI-only resource management: creation, rename and deletion.
			"POST /api/addons/resources":                    true,
			"POST /api/addons/resources/:resourceId/rename": true,
			"POST /api/addons/resources/:resourceId/delete": true,
			"POST /api/addons/resources/:resourceId/apply":  true,
			// The undo of one change a chat made at once: a browser session only.
			"POST /api/addons/resources/:resourceId/changes/:changeId/undo": true,
			// The UI-only data recovery: backups, restore and purge.
			"POST /api/addons/recovery/portable/inventory": true,
			"POST /api/addons/recovery/portable/export":    true,
			"POST /api/addons/recovery/portable/preview":   true,
			"POST /api/addons/recovery/portable/restore":   true,
			"POST /api/addons/recovery/portable/handoff":   true,
			"POST /api/addons/:id/recovery/backup":         true,
			"POST /api/addons/:id/recovery/verify":         true,
			"POST /api/addons/:id/recovery/restore":        true,
			"POST /api/addons/:id/recovery/delete-backup":  true,
			"POST /api/addons/:id/recovery/prune":          true,
			"POST /api/addons/:id/purge":                   true,
			// Update detection: the check and the explicit upgrade.
			"POST /api/addons/:id/update/check": true,
			"POST /api/addons/:id/upgrade":      true,
			// Host access: the install with an approval, and the preview that
			// issues its nonce. Browser session only, except the preview.
			"POST /api/addons/trusted-publishers/preview": true,
			"POST /api/addons/trusted-publishers":         true,
			"POST /api/addons/host-grants/preview":        true,
			"POST /api/addons/host-grants/install":        true,
			// The install queue: approved installs that run in the background.
			// Browser session only, like the install.
			"POST /api/addons/host-grants/queue": true,
			// Install from a file: staging a zip on the owner. It runs nothing.
			"POST /api/addons/files":        true,
			"POST /api/addons/files/review": true,
		}))
		// The grant changes and the conversation selection are PUT and DELETE;
		// nothing else uses those methods.
		changes := map[string]bool{}
		for _, r := range e.Routes() {
			if strings.HasPrefix(r.Path, "/api/addons") && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
				changes[r.Method+" "+r.Path] = true
			}
		}
		Expect(changes).To(Equal(map[string]bool{
			"PUT /api/addons/resources/:resourceId/grants/:userId":                true,
			"DELETE /api/addons/resources/:resourceId/grants/:userId":             true,
			"PUT /api/addons/conversations/:conversationId/selection/:addonId":    true,
			"DELETE /api/addons/conversations/:conversationId/selection/:addonId": true,
			// Host access: the edit, the blanket switch and the deny rules.
			"PUT /api/addons/host-grants/blanket": true,
			// A person's own reminders of a resource: a browser session only.
			"PUT /api/addons/:id/reminders/:resource":    true,
			"PUT /api/addons/:id/places":                 true,
			"DELETE /api/addons/:id/places/:destination": true,
			"DELETE /api/addons/:id/places/channels":     true,
			"PUT /api/addons/host-grants/deny":           true,
			"PUT /api/addons/host-grants/:addonId":       true,
			"DELETE /api/addons/host-grants/:addonId":    true,
			// Install from a file: a staged file can be removed.
			"DELETE /api/addons/trusted-publishers/:id": true,
			"DELETE /api/addons/files/:fileId":          true,
		}))
		// Reading a proposal, the caller's own pending ones, the owner's list of
		// unresolved ones and the two private artifact reads are the only
		// registered GETs.
		reads := map[string]bool{}
		for _, r := range e.Routes() {
			if strings.HasPrefix(r.Path, "/api/addons") && r.Method == http.MethodGet {
				reads[r.Path] = true
			}
		}
		Expect(reads).To(Equal(map[string]bool{"/api/addons/:id/places": true, "/api/addons/proposals": true, "/api/addons/proposals/:id": true, "/api/addons/resources/:resourceId/proposals": true, "/api/addons/artifacts/:id": true, "/api/addons/artifacts/:id/download": true, "/api/addons/apps": true, "/api/addons/apps/:id/icon": true, "/api/addons/apps/:id/glyph": true, "/api/addons/:id/assets/:digest/*": true,
			"/api/addons/trusted-publishers":      true,
			"/api/addons/:id/recovery":            true,
			"/api/addons/recovery/retained":       true,
			"/api/addons/:id/update":              true,
			"/api/addons/:id/reminders/:resource": true,
			"/api/addons/host-grants":             true,
			"/api/addons/files/:fileId":           true,
			"/api/addons/resources":               true, "/api/addons/resources/:resourceId/grants": true, "/api/addons/resources/:resourceId/users": true,
			"/api/addons/resources/:resourceId/operations/:operationId": true, "/api/addons/conversations/:conversationId/selection/:addonId": true}))
	})
	It("reserves every first path segment the host registers under /api/addons", func() {
		// An add-on ID that equals a registered literal segment would have its
		// asset URL captured by that segment's own routes.
		segments := map[string]bool{}
		for _, r := range e.Routes() {
			rest, ok := strings.CutPrefix(r.Path, "/api/addons/")
			if !ok {
				continue
			}
			first, _, _ := strings.Cut(rest, "/")
			// A parameter or the group's own catch-all is not a literal segment.
			if !strings.HasPrefix(first, ":") && first != "*" {
				segments[first] = true
			}
		}
		Expect(segments).NotTo(BeEmpty())
		for first := range segments {
			Expect(contract.ReservedAddonID(first)).To(BeTrue(), "the host registers /api/addons/"+first+" but it is not a reserved add-on ID")
		}
	})
	It("gates the artifact routes by authentication and feature", func() {
		get := func(path string, mutate func(*http.Request)) int {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			mutate(r)
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			return w.Code
		}
		id := "a" + strings.Repeat("0", 32)
		for _, path := range []string{"/api/addons/artifacts/" + id, "/api/addons/artifacts/" + id + "/download"} {
			Expect(get(path, func(r *http.Request) {})).To(Equal(http.StatusUnauthorized), path)
			Expect(get(path, func(r *http.Request) { forged(r) })).To(Equal(http.StatusUnauthorized), path)
			Expect(get(path, bearer("plain"))).To(Equal(http.StatusForbidden), path)
			// Administration is not access to another user's file.
			Expect(get(path, bearer("granted"))).To(Equal(reached), path)
		}
	})
	It("gates the reminder routes by authentication and feature", func() {
		for _, route := range [][2]string{{http.MethodGet, ""}, {http.MethodPut, ""}, {http.MethodPost, "/test"}} {
			for want, mutate := range map[int]func(*http.Request){
				http.StatusUnauthorized: forged,
				http.StatusForbidden:    bearer("plain"),
			} {
				r := httptest.NewRequest(route[0], "/api/addons/notes/reminders/r1"+route[1], nil)
				mutate(r)
				w := httptest.NewRecorder()
				e.ServeHTTP(w, r)
				Expect(w.Code).To(Equal(want), route[0]+route[1])
			}
		}
	})
	// registryMatches checks that the registry rows of the feature under a
	// prefix are exactly the routes registered under it.
	registryMatches := func(prefix string) {
		registered := map[string]bool{}
		for _, entry := range auth.RouteFeatureRegistry {
			if entry.Feature == auth.FeatureAddons && strings.HasPrefix(entry.Pattern, prefix) {
				registered[entry.Method+" "+entry.Pattern] = true
			}
		}
		count := 0
		for _, r := range e.Routes() {
			if strings.HasPrefix(r.Path, prefix) && (r.Method == http.MethodGet || r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete) {
				count++
				Expect(registered).To(HaveKey(r.Method+" "+r.Path), "an addon route without a feature registry entry")
			}
		}
		Expect(count).To(Equal(len(registered)), "the registry holds exactly the registered addon routes")
	}
	It("lists every registered addon route in the feature registry", func() { registryMatches("/api/addons") })
	It("keeps the sharing routes out of the feature registry and open to accounts without the add-ons feature", func() {
		for _, entry := range auth.RouteFeatureRegistry {
			Expect(entry.Pattern).NotTo(HavePrefix("/api/shares"), "a kind names the feature its resources need, not the route")
		}
		get := func(path string, mutate func(*http.Request)) int {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			mutate(r)
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			return w.Code
		}
		for _, path := range []string{"/api/shares/example:note", "/api/shares/example:note/r1/grants", "/api/shares/example:note/r1/users?q=ab"} {
			Expect(get(path, forged)).To(Equal(http.StatusUnauthorized), path)
		}
		// The listing accepts a key and reaches the handler, which has no
		// gateway here, with or without the add-ons feature.
		Expect(get("/api/shares/example:note", bearer("plain"))).To(Equal(reached))
		Expect(get("/api/shares/example:note", bearer("granted"))).To(Equal(reached))
	})
	It("gates the apps routes by authentication, feature and administration", func() {
		do := func(method, path, body string, mutate func(*http.Request)) int {
			r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
			r.Header.Set("Content-Type", "application/json")
			mutate(r)
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			return w.Code
		}
		start := `{"operationId":"op","generation":1}`
		for _, path := range []string{"/api/addons/apps", "/api/addons/apps/sample/icon?generation=1", "/api/addons/apps/sample/glyph?generation=1"} {
			Expect(do("GET", path, "", func(r *http.Request) {})).To(Equal(http.StatusUnauthorized), path)
			Expect(do("GET", path, "", func(r *http.Request) { forged(r) })).To(Equal(http.StatusUnauthorized), path)
			Expect(do("GET", path, "", bearer("plain"))).To(Equal(http.StatusForbidden), path)
			// The feature is enough to read; the test application has no owner.
			Expect(do("GET", path, "", bearer("granted"))).To(Equal(reached), path)
		}
		for _, path := range []string{"/api/addons/apps/sample/start", "/api/addons/apps/sample/stop"} {
			Expect(do("POST", path, start, func(r *http.Request) {})).To(Equal(http.StatusUnauthorized), path)
			Expect(do("POST", path, start, bearer("plain"))).To(Equal(http.StatusForbidden), path)
			// The feature alone never starts or stops an addon.
			Expect(do("POST", path, start, bearer("granted"))).To(Equal(http.StatusForbidden), path)
			Expect(do("POST", path, "{}", bearer("granted"))).To(Equal(http.StatusForbidden), path)
			Expect(do("POST", path, start, bearer("admin"))).To(Equal(reached), path)
		}
	})
	It("gates the proposal routes by feature and refuses a confirmation from a key before the owner is asked", func() {
		do := func(method, path, body string, mutate func(*http.Request)) int {
			r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
			r.Header.Set("Content-Type", "application/json")
			mutate(r)
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			return w.Code
		}
		propose := `{"addonId":"sample","resourceId":"r","operationId":"op","generation":1,"action":"write","arguments":{}}`
		Expect(do("POST", "/api/addons/proposals", propose, func(r *http.Request) {})).To(Equal(http.StatusUnauthorized))
		Expect(do("POST", "/api/addons/proposals", propose, bearer("plain"))).To(Equal(http.StatusForbidden))
		Expect(do("GET", "/api/addons/proposals/op", "", bearer("plain"))).To(Equal(http.StatusForbidden))
		Expect(do("GET", "/api/addons/resources/r/proposals?state=unresolved", "", bearer("plain"))).To(Equal(http.StatusForbidden))
		// A key, even a granted one, is never a confirmation surface.
		Expect(do("GET", "/api/addons/resources/r/proposals?state=unresolved", "", bearer("granted"))).To(Equal(http.StatusForbidden))
		// A granted key clears the gates; the test application has no owner.
		Expect(do("POST", "/api/addons/proposals", propose, bearer("granted"))).To(Equal(reached))
		Expect(do("GET", "/api/addons/proposals/op", "", bearer("granted"))).To(Equal(reached))
		Expect(do("POST", "/api/addons/proposals/op/reconcile", "", bearer("granted"))).To(Equal(reached))
		// A confirmation by a key, even an administrator's, is a denial and is
		// never forwarded.
		for _, id := range []string{"admin", "granted"} {
			Expect(do("POST", "/api/addons/proposals/op/confirm", `{"digest":"d"}`, bearer(id))).To(Equal(http.StatusForbidden), id)
		}
	})
})

var _ = Describe("explicit local-owner mode on the registered routes", func() {
	build := func(mode string, authOn bool) (*echo.Echo, *application.Application) {
		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		opts := []config.AppOption{config.WithContext(ctx), config.WithSystemState(state), config.WithAddons(config.AddonConfig{OwnershipMode: mode})}
		if authOn {
			opts = append(opts, config.WithAuthEnabled(true), config.WithAuthDatabaseURL(":memory:"), config.WithAuthAPIKeyHMACSecret(routeSecret))
		}
		app, err := application.New(opts...)
		Expect(err).NotTo(HaveOccurred())
		e := echo.New()
		e.Use(auth.Middleware(app.AuthDB(), app.ApplicationConfig()))
		routes.RegisterAddonRoutes(e, app, nil)
		return e, app
	}
	post := func(e *echo.Echo, action string, mutate func(*http.Request)) int {
		body := `{"addonId":"sample","operationId":"op","generation":1,"action":"` + action + `","arguments":{}}`
		r := httptest.NewRequest(http.MethodPost, "/api/addons/dispatch", bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		if mutate != nil {
			mutate(r)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	// The test application has no addon gateway: a request that clears every
	// gate reaches the handler and reports the addons as unavailable.
	const reached = http.StatusServiceUnavailable

	It("lets callers through only when the deployment selected local-owner mode", func() {
		named, app := build("", false)
		Expect(app.AddonOwnershipMode()).To(Equal("named-user"))
		Expect(post(named, "read", nil)).To(Equal(http.StatusUnauthorized))
		Expect(post(named, "enable", nil)).To(Equal(http.StatusUnauthorized))
		explicit, app := build("named-user", false)
		Expect(app.AddonOwnershipMode()).To(Equal("named-user"))
		Expect(post(explicit, "read", nil)).To(Equal(http.StatusUnauthorized))

		local, app := build("local-owner", false)
		Expect(app.AddonOwnershipMode()).To(Equal("local-owner"))
		Expect(post(local, "read", nil)).To(Equal(reached))
		Expect(post(local, "enable", nil)).To(Equal(reached))
		// A forged named actor header changes nothing in either mode.
		forged := func(r *http.Request) { r.Header.Set("X-Forwarded-Actor", "admin") }
		Expect(post(named, "read", forged)).To(Equal(http.StatusUnauthorized))
		// An unknown mode never grants anything.
		bogus, _ := build("everyone", false)
		Expect(post(bogus, "read", nil)).To(Equal(http.StatusUnauthorized))
	})

	It("keeps authentication, the feature gate and administration when accounts exist", func() {
		e, app := build("local-owner", true)
		gdb := app.AuthDB()
		keys := map[string]string{}
		for id, role := range map[string]string{"admin": auth.RoleAdmin, "plain": auth.RoleUser, "granted": auth.RoleUser} {
			Expect(gdb.Create(&auth.User{ID: id, Email: id + "@example.test", Name: id, Provider: auth.ProviderLocal, Role: role, Status: auth.StatusActive}).Error).To(Succeed())
			token, _, err := auth.CreateAPIKey(gdb, id, "test", role, routeSecret, nil)
			Expect(err).NotTo(HaveOccurred())
			keys[id] = token
		}
		Expect(gdb.Create(&auth.UserPermission{ID: uuid.NewString(), UserID: "granted", Permissions: auth.PermissionMap{auth.FeatureAddons: true}}).Error).To(Succeed())
		bearer := func(id string) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+keys[id]) }
		}
		Expect(post(e, "read", nil)).To(Equal(http.StatusUnauthorized))
		Expect(post(e, "read", bearer("plain"))).To(Equal(http.StatusForbidden))
		Expect(post(e, "read", bearer("granted"))).To(Equal(reached))
		Expect(post(e, "enable", bearer("granted"))).To(Equal(http.StatusForbidden))
		Expect(post(e, "enable", bearer("admin"))).To(Equal(reached))
	})
})
