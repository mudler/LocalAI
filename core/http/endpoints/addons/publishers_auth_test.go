// SPDX-License-Identifier: MIT
//go:build auth

package addons

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestPublisherAdminRoutes(t *testing.T) {
	db, e := auth.InitDB(filepath.Join(t.TempDir(), "auth.db"))
	if e != nil {
		t.Fatal(e)
	}
	sessions := map[string]string{}
	for _, role := range []string{auth.RoleUser, auth.RoleAdmin} {
		if e = db.Create(&auth.User{ID: role, Email: role + "@example.org", Role: role, Status: auth.StatusActive}).Error; e != nil {
			t.Fatal(e)
		}
		sessions[role], e = auth.CreateSession(db, role, "secret")
		if e != nil {
			t.Fatal(e)
		}
	}
	s, e := publishers.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	g := &gateway.Gateway{PublisherStore: s, PublisherAdmin: func(ctx context.Context, a contract.Actor) error { return auth.ValidateAddonActor(ctx, db, a, true) }}
	router := echo.New()
	cfg := &config.ApplicationConfig{}
	cfg.Auth.APIKeyHMACSecret = "secret"
	router.Use(auth.Middleware(db, cfg))
	group := router.Group("/api/addons", BrowserProtection())
	group.GET("/trusted-publishers", ManagePublishers(g, db, "list"))
	group.POST("/trusted-publishers/preview", ManagePublishers(g, db, "preview"))
	for _, c := range []struct {
		role, method, path, confirm string
		want                        int
	}{{auth.RoleUser, "GET", "", "", 403}, {auth.RoleAdmin, "GET", "", "", 200}, {auth.RoleUser, "POST", "/preview", "trusted-publishers", 403}, {auth.RoleAdmin, "POST", "/preview", "", 403}, {auth.RoleAdmin, "POST", "/preview", "trusted-publishers", 400}} {
		r := httptest.NewRequest(c.method, "/api/addons/trusted-publishers"+c.path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "session", Value: sessions[c.role]})
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set(ConfirmHeader, c.confirm)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != c.want && !(c.want == 403 && rec.Code == 401) {
			t.Errorf("%+v: %d %s", c, rec.Code, rec.Body.String())
		}
	}
}
