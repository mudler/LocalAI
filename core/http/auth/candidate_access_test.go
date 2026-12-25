//go:build auth

package auth_test

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("CheckModelAccess", func() {
	var (
		db   *gorm.DB
		user *auth.User
		c    echo.Context
	)

	BeforeEach(func() {
		db = testDB()
		user = createTestUser(db, "candidate@example.com", auth.RoleUser, auth.ProviderGitHub)
		c = echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), httptest.NewRecorder())
		c.Set("auth_user", user)
	})

	limit := func(model string, requests int64) {
		_, err := auth.CreateOrUpdateQuotaRule(db, user.ID, model, &requests, nil, 3600)
		Expect(err).ToNot(HaveOccurred())
	}

	It("refuses a model outside the allowlist, except for admins", func() {
		Expect(auth.UpdateModelAllowlist(db, user.ID, auth.ModelAllowlist{Enabled: true, Models: []string{"router"}})).To(Succeed())
		denied := auth.CheckModelAccess(c, db, "big-model")
		Expect(denied).ToNot(BeNil())
		Expect(denied.Status).To(Equal(http.StatusForbidden))

		user.Role = auth.RoleAdmin
		Expect(auth.CheckModelAccess(c, db, "big-model")).To(BeNil())
	})

	It("applies the quota of the candidate", func() {
		limit("big-model", 0)
		denied := auth.CheckModelAccess(c, db, "big-model")
		Expect(denied).ToNot(BeNil())
		Expect(denied.Status).To(Equal(http.StatusTooManyRequests))
		Expect(auth.CheckModelAccess(c, db, "small-model")).To(BeNil())
	})

	// RequireQuota already counted the request against the rule for all
	// models when it admitted the router model.
	It("does not count a request a second time against the global quota", func() {
		limit("", 2)
		exceeded, _, _ := auth.QuotaExceeded(db, user.ID, "router")
		Expect(exceeded).To(BeFalse())
		Expect(auth.CheckModelAccess(c, db, "big-model")).To(BeNil())
		exceeded, _, _ = auth.QuotaExceeded(db, user.ID, "router")
		Expect(exceeded).To(BeFalse())
	})
})
