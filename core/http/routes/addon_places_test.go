// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	endpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Add-on place routes", func() {
	const secret = "addon-places-secret"
	var (
		e            *echo.Echo
		key, session string
	)
	BeforeEach(func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "ann", Email: "ann@example.test", Name: "ann", Provider: auth.ProviderLocal, Role: auth.RoleAdmin, Status: auth.StatusActive}).Error).To(Succeed())
		key, _, err = auth.CreateAPIKey(db, "ann", "test", auth.RoleAdmin, secret, nil)
		Expect(err).NotTo(HaveOccurred())
		session, err = auth.CreateSession(db, "ann", secret)
		Expect(err).NotTo(HaveOccurred())
		store, err := delegations.NewGormStore(db)
		Expect(err).NotTo(HaveOccurred())
		app := config.NewApplicationConfig()
		app.Auth.Enabled, app.Auth.APIKeyHMACSecret = true, secret
		e = echo.New()
		e.Use(auth.Middleware(db, app))
		routes.RegisterAddonPlaceRoutes(e, endpoints.PlaceDeps{
			Asks: func(_ context.Context, _ contract.Actor, id string) (endpoints.DelegationAsks, bool, error) {
				return endpoints.DelegationAsks{Ops: []string{contract.ConnectorNotifyOp}}, id == "notes", nil
			},
			Store: store,
			Owner: func(u string) string { return u },
		}, db, auth.AddonModeNamedUser)
	})
	do := func(method, path string, mod func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/addons/"+path, strings.NewReader(`{"place":"inbox"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(endpoints.ConfirmHeader, "notes")
		if mod != nil {
			mod(r)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	browser := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "session", Value: session}) }

	all := [][2]string{{http.MethodGet, "notes/places"}, {http.MethodPut, "notes/places"}, {http.MethodDelete, "notes/places/x"}, {http.MethodDelete, "notes/places/channels"}, {http.MethodPost, "notes/places/test"}}

	It("refuses an anonymous caller on every route", func() {
		for _, r := range all {
			Expect(do(r[0], r[1], nil).Code).To(Equal(http.StatusUnauthorized), r[0]+" "+r[1])
		}
	})

	It("refuses the writes and the test of an API key, and lets a browser session through", func() {
		for _, r := range all[1:] {
			w := do(r[0], r[1], func(q *http.Request) { q.Header.Set("Authorization", "Bearer "+key) })
			Expect(w.Code).To(Equal(http.StatusForbidden), r[0]+" "+w.Body.String())
			Expect(w.Body.String()).To(ContainSubstring("not_human_surface"))
			// The session is accepted: this server has no connectors.
			w = do(r[0], r[1], browser)
			Expect(w.Code).To(Equal(http.StatusServiceUnavailable), r[0]+" "+w.Body.String())
		}
	})

	It("is listed for the addons feature", func() {
		for _, r := range all {
			path := "/api/addons/:id/places" + strings.TrimPrefix(r[1], "notes/places")
			path = strings.Replace(path, "/x", "/:destination", 1)
			Expect(auth.RouteFeatureRegistry).To(ContainElement(auth.RouteFeature{Method: r[0], Pattern: path, Feature: auth.FeatureAddons}))
		}
	})
})
