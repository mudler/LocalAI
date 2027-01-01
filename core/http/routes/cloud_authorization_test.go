//go:build auth

// SPDX-License-Identifier: MIT
package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Cloud authorization", func() {
	It("limits the shared login and status to administrators, with state shared by frontends", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(sqlDB.Close)
		session := func(role string) string {
			u := &auth.User{ID: role, Email: role + "@example.org", Role: role, Status: auth.StatusActive, Provider: auth.ProviderLocal}
			Expect(db.Create(u).Error).To(Succeed())
			token, err := auth.CreateSession(db, u.ID, "")
			Expect(err).NotTo(HaveOccurred())
			return token
		}
		user, admin := session(auth.RoleUser), session(auth.RoleAdmin)
		dir := GinkgoT().TempDir()
		cl := config.NewModelConfigLoader(dir)
		Expect(os.WriteFile(filepath.Join(dir, "cloud.yaml"), []byte("name: cloud\nbackend: cloud-proxy\nknown_usecases: [chat]\nproxy:\n  oauth: openai\n"), 0600)).To(Succeed())
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		key, err := connectors.NewKey()
		Expect(err).NotTo(HaveOccurred())
		newServer := func() *echo.Echo {
			s, err := modelauth.New(db, "", func(context.Context) ([]byte, error) { return key, nil })
			Expect(err).NotTo(HaveOccurred())
			e := echo.New()
			e.Use(auth.Middleware(db, &config.ApplicationConfig{}))
			e.Use(auth.RequireRouteFeature(db))
			e.GET("/api/models/authorization/:name", localai.CloudAuthorizationEndpoint(cl, s), auth.RequireAdmin())
			e.POST("/api/models/authorization/:name", localai.UpdateCloudAuthorizationEndpoint(cl, s), auth.RequireAdmin())
			return e
		}
		first, second := newServer(), newServer()
		call := func(e *echo.Echo, method, token string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, "/api/models/authorization/cloud", strings.NewReader(`{"action":"start"}`))
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			e.ServeHTTP(w, req)
			return w
		}
		for _, method := range []string{"POST", "GET"} {
			Expect(call(first, method, "").Code).To(Equal(http.StatusUnauthorized))
			Expect(call(first, method, user).Code).To(Equal(http.StatusForbidden))
		}
		start := call(first, "POST", admin)
		Expect(start.Code).To(Equal(200), start.Body.String())
		Expect(start.Body.String()).To(ContainSubstring("https://auth.openai.com/"))
		Expect(start.Body.String()).NotTo(ContainSubstring("code_verifier"))
		Expect(start.Header().Get("Cache-Control")).To(Equal("no-store"))
		status := call(second, "GET", admin)
		Expect(status.Code).To(Equal(200), status.Body.String())
		Expect(status.Body.String()).To(MatchJSON(`{"oauth":"openai","connected":false}`))
		Expect(call(second, "POST", admin).Code).To(Equal(200))
	})
})
