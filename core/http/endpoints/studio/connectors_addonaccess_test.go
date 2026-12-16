// SPDX-License-Identifier: MIT
package studio

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a connector call whose add-on access cannot be checked", func() {
	It("answers 503, so a client retries and does not read a refusal", func() {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/chats/connectors/kinds", nil), rec)
		Expect(failConnector(c, fmt.Errorf("check: %w", gateway.ErrUnavailable))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("a trigger request whose add-on access cannot be checked", func() {
	It("answers 503", func() {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/chats/triggers/sources", nil), rec)
		Expect(failTrigger(c, fmt.Errorf("check: %w", gateway.ErrUnavailable))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})
