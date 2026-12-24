//go:build auth

package localai

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These handlers resolve their model themselves, whatever the content type.
var _ = Describe("Decision model access", func() {
	DescribeTable("checks the model the handler runs",
		func(handler echo.HandlerFunc, body string) {
			db, err := auth.InitDB(":memory:")
			Expect(err).ToNot(HaveOccurred())
			user := &auth.User{ID: "decisions", Role: auth.RoleUser, Status: auth.StatusActive, Subject: "decisions"}
			Expect(db.Create(user).Error).To(Succeed())
			Expect(auth.UpdateModelAllowlist(db, user.ID, auth.ModelAllowlist{Enabled: true, Models: []string{"small"}})).To(Succeed())

			req := httptest.NewRequest(http.MethodPost, "/v1/systemone?model=small", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(req, rec)
			c.Set("auth_user", user)
			Expect(auth.RequireModelAccess(db)(handler)(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		},
		// Data after the JSON value and a second model key are refused by the
		// binder of these handlers; the body is otherwise read after the
		// global check, which sees the same model here.
		Entry("systemone", SystemOneEndpoint(nil), `{"model":"big","state":"s","questions":{"q":{"type":"noul","instructions":"i"}}}`),
		Entry("permute", SystemOnePermuteEndpoint(nil), `{"request":{"model":"big","state":"s","questions":{"q":{"type":"noul","instructions":"i"}}}}`),
		Entry("separate", SystemOneSeparateEndpoint(nil), `{"model":"big"}`),
	)
})
