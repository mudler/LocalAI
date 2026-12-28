package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/privacy"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("A realtime session of a zero-retention request", func() {
	DescribeTable("is refused, because the session does not carry the level",
		func(method string, handler func() echo.HandlerFunc) {
			status := func(level privacy.Level) int {
				req := httptest.NewRequest(method, "/v1/realtime?model=m", strings.NewReader("{}"))
				req = req.WithContext(privacy.WithLevel(req.Context(), level))
				rec := httptest.NewRecorder()
				c := echo.New().NewContext(req, rec)
				if err := handler()(c); err != nil {
					c.Error(err)
				}
				return rec.Code
			}
			Expect(status(privacy.ZeroRetention)).To(Equal(http.StatusForbidden))
			Expect(status(privacy.MemoryOff)).NotTo(Equal(http.StatusForbidden))
		},
		Entry("websocket", http.MethodGet, func() echo.HandlerFunc { return Realtime(&application.Application{}) }),
		Entry("webrtc", http.MethodPost, func() echo.HandlerFunc { return RealtimeCalls(&application.Application{}) }),
	)
})
