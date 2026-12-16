//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

type requestMark struct{}

// savedChange is one call of the save function of the route.
type savedChange struct {
	by     contract.Actor
	user   string
	list   auth.AddonAllowlist
	marked bool
}

var _ = Describe("Admin user add-on access routes", Label("auth"), func() {
	var (
		db                        *gorm.DB
		e                         *echo.Echo
		adminSession, userSession string
		user                      *auth.User
		listCtx                   context.Context
		listBy                    contract.Actor
		admin                     *auth.User
		saved                     []savedChange
		warning                   string
	)

	BeforeEach(func() {
		var err error
		db, err = auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		appConfig := config.NewApplicationConfig()
		appConfig.Auth.Enabled = true

		admin = createRouteTestUser(db, "ua-admin@test.com", auth.RoleAdmin)
		saved, warning = nil, ""
		user = createRouteTestUser(db, "ua-user@test.com", auth.RoleUser)
		adminSession, err = auth.CreateSession(db, admin.ID, "")
		Expect(err).NotTo(HaveOccurred())
		userSession, err = auth.CreateSession(db, user.ID, "")
		Expect(err).NotTo(HaveOccurred())

		e = echo.New()
		e.Use(auth.Middleware(db, appConfig))
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				c.SetRequest(c.Request().WithContext(context.WithValue(c.Request().Context(), requestMark{}, true)))
				return next(c)
			}
		})
		adminMw := auth.RequireAdmin()
		e.GET("/api/auth/admin/users", routes.AdminListUsersHandler(db), adminMw)
		// The application saves and then takes the removed add-ons away; the
		// spec records the call and saves like it does.
		save := func(ctx context.Context, by contract.Actor, userID string, a auth.AddonAllowlist) (string, error) {
			saved = append(saved, savedChange{by: by, user: userID, list: a, marked: ctx.Value(requestMark{}) == true})
			if _, _, err := auth.UpdateAddonAllowlist(db, userID, a); err != nil {
				return "", err
			}
			return warning, nil
		}
		e.PUT("/api/auth/admin/users/:id/addons", routes.AdminSetUserAddonsHandler(db, save), adminMw)
		e.GET("/api/auth/admin/features", routes.AdminFeaturesHandler(db, nil, func(ctx context.Context, by contract.Actor) []routes.AddonMeta {
			listCtx, listBy = ctx, by
			return []routes.AddonMeta{{ID: "a", Title: "A", Description: "first"}}
		}), adminMw)
	})

	put := func(id, body, session string) (int, string) {
		rec := doAuthRequest(e, "PUT", "/api/auth/admin/users/"+id+"/addons", []byte(body), withSession(session))
		return rec.Code, rec.Body.String()
	}
	listed := func() auth.AddonAllowlist {
		rec := doAuthRequest(e, "GET", "/api/auth/admin/users", nil, withSession(adminSession))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var resp struct {
			Users []struct {
				ID            string               `json:"id"`
				AllowedAddons *auth.AddonAllowlist `json:"allowed_addons"`
			} `json:"users"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		for _, u := range resp.Users {
			if u.ID == user.ID {
				Expect(u.AllowedAddons).NotTo(BeNil())
				return *u.AllowedAddons
			}
		}
		Fail("user not listed")
		return auth.AddonAllowlist{}
	}

	It("saves the list, drops duplicates and keeps ids that are not installed", func() {
		Expect(listed()).To(Equal(auth.AddonAllowlist{}))
		code, body := put(user.ID, `{"enabled":true,"addons":["a","gone","a"]}`, adminSession)
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(listed()).To(Equal(auth.AddonAllowlist{Enabled: true, Addons: []string{"a", "gone"}}))
	})

	It("refuses a malformed id or body and changes nothing", func() {
		for _, b := range []string{`{"enabled":true,"addons":["a","../x"]}`, `{"enabled":true,"addons":[""]}`, `{"enabled":`} {
			code, body := put(user.ID, b, adminSession)
			Expect(code).To(Equal(http.StatusBadRequest), body)
		}
		Expect(listed()).To(Equal(auth.AddonAllowlist{}))
	})

	It("refuses a body without enabled and keeps the restriction", func() {
		code, body := put(user.ID, `{"enabled":true,"addons":["a"]}`, adminSession)
		Expect(code).To(Equal(http.StatusOK), body)
		for _, b := range []string{`{}`, ``, `{"addons":["b"]}`, `{"enabled":null}`} {
			code, body = put(user.ID, b, adminSession)
			Expect(code).To(Equal(http.StatusBadRequest), "%q: %s", b, body)
			Expect(body).To(ContainSubstring("enabled is required"))
		}
		Expect(listed()).To(Equal(auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}}))
	})

	It("stores no add-ons in the all add-ons mode", func() {
		code, body := put(user.ID, `{"enabled":false,"addons":["a"]}`, adminSession)
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(body).NotTo(ContainSubstring(`"addons"`))
		Expect(listed()).To(Equal(auth.AddonAllowlist{}))
	})

	It("saves through the application's revocation, as the administrator, with the request context", func() {
		code, body := put(user.ID, `{"enabled":true,"addons":["a"]}`, adminSession)
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(body).NotTo(ContainSubstring(`"warning"`))
		Expect(saved).To(HaveLen(1))
		Expect(saved[0].user).To(Equal(user.ID))
		Expect(saved[0].list).To(Equal(auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}}))
		Expect(saved[0].by.UserID).To(Equal(admin.ID))
		Expect(saved[0].by.CredentialID).To(HavePrefix("session:"))
		Expect(saved[0].marked).To(BeTrue())
	})

	It("reports a revocation that did not finish as a warning, and the access stands", func() {
		warning = "the running work of the user could not be stopped"
		code, body := put(user.ID, `{"enabled":true,"addons":[]}`, adminSession)
		Expect(code).To(Equal(http.StatusOK), body)
		var resp struct {
			Warning       string              `json:"warning"`
			AllowedAddons auth.AddonAllowlist `json:"allowed_addons"`
		}
		Expect(json.Unmarshal([]byte(body), &resp)).To(Succeed())
		Expect(resp.Warning).To(Equal(warning))
		Expect(listed()).To(Equal(auth.AddonAllowlist{Enabled: true}))
	})

	It("answers 404 for an unknown user", func() {
		code, body := put("nobody", `{"enabled":true}`, adminSession)
		Expect(code).To(Equal(http.StatusNotFound), body)
	})

	It("refuses a caller who is not an administrator", func() {
		code, body := put(user.ID, `{"enabled":false}`, userSession)
		Expect(code).To(Equal(http.StatusForbidden), body)
	})

	It("lists the installed add-ons with the features", func() {
		rec := doAuthRequest(e, "GET", "/api/auth/admin/features", nil, withSession(adminSession))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring(`"addons":[{"id":"a","title":"A","description":"first"}]`))
		Expect(listCtx.Value(requestMark{})).To(Equal(true), "the list is read with the request context")
		// A frontend reads the list from the add-on owner, which checks again
		// that the reader is an administrator.
		Expect(listBy.UserID).To(Equal(admin.ID))
		Expect(listBy.Mode).To(Equal(auth.AddonModeNamedUser))
	})

	It("says when the installed add-ons cannot be read, not that there are none", func() {
		var list []routes.AddonMeta
		e.GET("/features-read", routes.AdminFeaturesHandler(db, nil, func(context.Context, contract.Actor) []routes.AddonMeta { return list }))
		get := func() string {
			rec := doAuthRequest(e, "GET", "/features-read", nil, withSession(adminSession))
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			return rec.Body.String()
		}

		Expect(get()).To(And(ContainSubstring(`"addons":[]`), ContainSubstring(`"addons_unavailable":true`)))
		list = []routes.AddonMeta{}
		Expect(get()).To(And(ContainSubstring(`"addons":[]`), Not(ContainSubstring("addons_unavailable"))))
	})
})
