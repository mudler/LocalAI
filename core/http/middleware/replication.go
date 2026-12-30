// SPDX-License-Identifier: MIT

package middleware

import (
	"net/http"
	"slices"

	"github.com/labstack/echo/v4"
)

// ReplicationAdmission gates new work. Read-only requests and the control
// and login routes must remain usable during an outage.
func ReplicationAdmission(admit func() error, writesOnGET ...string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			route := c.Path()
			switch c.Request().Method {
			case http.MethodOptions:
				return next(c)
			case http.MethodGet, http.MethodHead:
				// A connector OAuth callback stores credentials even though
				// the browser completes authorization with a GET.
				if !c.IsWebSocket() && !slices.Contains(writesOnGET, route) {
					return next(c)
				}
			}
			switch route {
			case "/api/replication", "/api/replication/run", "/api/auth/login", "/api/auth/logout", "/api/auth/token-login":
				return next(c)
			}
			if err := admit(); err != nil {
				c.Response().Header().Set("Retry-After", "30")
				return c.JSON(http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": err.Error(), "type": "replication_overdue", "code": 503}})
			}
			return next(c)
		}
	}
}
