//go:build auth

package routes_test

import (
	"encoding/json"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/routes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("GET /api/auth/user-limit", Label("auth"), func() {
	var (
		e            *echo.Echo
		adminSession string
		userSession  string
	)

	BeforeEach(func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		appConfig := config.NewApplicationConfig()
		appConfig.Auth.Enabled = true

		admin := createRouteTestUser(db, "ul-admin@test.com", auth.RoleAdmin)
		user := createRouteTestUser(db, "ul-user@test.com", auth.RoleUser)
		// Five more accounts, and one agent worker that takes no place.
		for _, mail := range []string{"a@t.com", "b@t.com", "c@t.com", "d@t.com", "e@t.com"} {
			createRouteTestUser(db, mail, auth.RoleUser)
		}
		Expect(db.Create(&auth.User{ID: "worker", Email: "w@t.com", Provider: auth.ProviderAgentWorker,
			Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		adminSession, err = auth.CreateSession(db, admin.ID, "")
		Expect(err).NotTo(HaveOccurred())
		userSession, err = auth.CreateSession(db, user.ID, "")
		Expect(err).NotTo(HaveOccurred())

		e = echo.New()
		e.Use(auth.Middleware(db, appConfig))
		e.GET("/api/auth/user-limit", routes.UserLimitHandler(db), auth.RequireAdmin())
		DeferCleanup(func() { auth.SetUserLimitSource(nil) })
	})

	It("gives an administrator the maximum and the places used", func() {
		auth.SetUserLimitSource(func() int { return 10 })
		rec := doAuthRequest(e, "GET", "/api/auth/user-limit", nil, withSession(adminSession))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var out map[string]int
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out).To(Equal(map[string]int{"max": 10, "used": 7}))
	})

	It("answers max 0 when there is no limit", func() {
		rec := doAuthRequest(e, "GET", "/api/auth/user-limit", nil, withSession(adminSession))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var out map[string]int
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out["max"]).To(Equal(0))
		Expect(out["used"]).To(Equal(7))
	})

	It("refuses a user who is not an administrator", func() {
		auth.SetUserLimitSource(func() int { return 10 })
		rec := doAuthRequest(e, "GET", "/api/auth/user-limit", nil, withSession(userSession))
		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})
})
