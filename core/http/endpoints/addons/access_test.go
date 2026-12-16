// SPDX-License-Identifier: MIT
//go:build auth

package addons

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/pins"
	"github.com/mudler/LocalAI/core/services/addons/usersettings"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("pins and user settings of an add-on the user may not use", func() {
	var (
		s     *appsStack
		e     *echo.Echo
		store *pins.FileStore
	)

	BeforeEach(func() {
		s = newAppsStack()
		s.manager.SetAccess(auth.NewManagerAddonAccess(s.db, auth.AddonModeNamedUser))
		var err error
		store, err = pins.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Replace(context.Background(), "carol", []string{"notes"})).To(Succeed())
		settings, err := usersettings.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		e = echo.New()
		e.Use(auth.Middleware(s.db, s.cfg))
		svc := &pins.Service{Store: store}
		e.GET("/api/addons/pins", GetPins(s.gateway, s.db, svc))
		e.PUT("/api/addons/pins", PutPins(s.gateway, s.db, svc))
		e.GET("/api/addons/:id/user-settings", GetUserSettings(GatewayUserSettings(s.gateway), settings, s.db))
	})

	restrict := func() {
		GinkgoHelper()
		Expect(s.db.Model(&auth.UserPermission{}).Where("user_id = ?", "carol").
			Update("allowed_addons", auth.AddonAllowlist{Enabled: true}).Error).To(Succeed())
	}

	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+s.tokens["carol"])
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	It("leaves its pin out, keeps it stored and drops a new one", func() {
		_, body := do(http.MethodGet, "/api/addons/pins", "")
		Expect(body).To(Equal(`["notes"]`))
		restrict()
		code, body := do(http.MethodGet, "/api/addons/pins", "")
		Expect(code).To(Equal(200), body)
		Expect(body).To(Equal(`[]`))
		code, body = do(http.MethodPut, "/api/addons/pins", `["notes"]`)
		Expect(code).To(Equal(200), body)
		Expect(body).To(Equal(`[]`))
		Expect(store.List(context.Background(), "carol")).To(ConsistOf(HaveField("AddonID", "notes")), "the hidden pin is kept")
	})

	It("answers for its settings as for an unknown add-on", func() {
		code, body := do(http.MethodGet, "/api/addons/notes/user-settings", "")
		Expect(code).To(Equal(200), body)
		restrict()
		unknownCode, unknown := do(http.MethodGet, "/api/addons/nothing/user-settings", "")
		code, body = do(http.MethodGet, "/api/addons/notes/user-settings", "")
		Expect(unknownCode).To(Equal(404))
		Expect(code).To(Equal(unknownCode))
		Expect(body).To(Equal(unknown))
	})

	It("is unavailable on both when the list cannot be read", func() {
		// The account check of the gateway passes; only the add-on check fails.
		s.manager.SetAccess(func(context.Context, contract.Actor, string) error { return auth.ErrAddonUnavailable })
		for _, path := range []string{"/api/addons/pins", "/api/addons/notes/user-settings"} {
			code, body := do(http.MethodGet, path, "")
			Expect(code).To(Equal(503), path+" "+body)
		}
	})
})
