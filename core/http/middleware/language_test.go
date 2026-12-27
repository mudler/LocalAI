package middleware_test

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("RequestLanguage", func() {
	seen := func(header map[string]string) string {
		e := echo.New()
		got := "unset"
		e.Use(middleware.RequestLanguage())
		e.GET("/", func(c echo.Context) error {
			got = contract.LanguageFrom(c.Request().Context())
			return c.NoContent(http.StatusNoContent)
		})
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusNoContent))
		return got
	}

	It("takes the language the interface sends before the one of the browser", func() {
		Expect(seen(map[string]string{contract.LanguageHeader: "it", "Accept-Language": "en-US,en;q=0.9"})).To(Equal("it"))
	})
	It("falls back to the first language of Accept-Language by quality", func() {
		Expect(seen(map[string]string{"Accept-Language": "en;q=0.5, pt-br;q=0.8"})).To(Equal("pt-BR"))
	})
	It("says nothing for a request that names none, or a malformed one", func() {
		Expect(seen(nil)).To(BeEmpty())
		Expect(seen(map[string]string{contract.LanguageHeader: "not a tag!", "Accept-Language": "*"})).To(BeEmpty())
	})
})
