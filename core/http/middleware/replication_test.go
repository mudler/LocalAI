// SPDX-License-Identifier: MIT

package middleware_test

import (
	"errors"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/middleware"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication admission", func() {
	It("keeps reads, login and recovery controls available and stops new work, including auth administration", func() {
		blocked := true
		e := echo.New()
		e.Use(middleware.ReplicationAdmission(func() error {
			if blocked {
				return errors.New("paused")
			}
			return nil
		}, "/api/chats/connectors/oauth/callback", "/api/chats/mcp-connectors/oauth/callback"))
		for _, tc := range []struct {
			method, path string
			want         int
		}{
			{"POST", "/api/auth/login", 204},
			{"PUT", "/api/auth/profile", 503},
			{"POST", "/api/auth/api-keys", 503},
			{"GET", "/api/replication/history", 204},
			{"PUT", "/api/replication", 204},
			{"POST", "/api/replication/run", 204},
			{"HEAD", "/v1/models", 204},
			{"DELETE", "/api/chats", 503},
			{"POST", "/v1/chat/completions", 503},
			{"GET", "/api/chats", 204},
			{"GET", "/api/auth/oidc/callback", 204},
			{"GET", "/api/chats/connectors/oauth/callback", 503},
			{"GET", "/api/chats/mcp-connectors/oauth/callback", 503},
			{"OPTIONS", "/api/chats/connectors/oauth/callback", 204},
			{"GET", "/ws", 503},
		} {
			e.Add(tc.method, tc.path, func(c echo.Context) error { return c.NoContent(204) })
			r := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.path == "/ws" {
				r.Header.Set("Upgrade", "websocket")
				r.Header.Set("Connection", "upgrade")
			}
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			Expect(w.Code).To(Equal(tc.want), tc.path)
			if tc.want == 503 {
				Expect(w.Header().Get("Retry-After")).To(Equal("30"))
				Expect(w.Body.String()).To(ContainSubstring("replication_overdue"))
			}
		}
		blocked = false
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", nil))
		Expect(w.Code).To(Equal(204))
	})
})
