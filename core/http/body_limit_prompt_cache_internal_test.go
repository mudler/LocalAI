package http

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The body limit of a prompt cache upload", func() {
	It("is left to the handler for the upload only, also with --upload-limit", func() {
		skipped := func(method, path string) bool {
			c := echo.New().NewContext(httptest.NewRequest(method, "/", nil), httptest.NewRecorder())
			c.SetPath(path)
			return bodyLimitSkipper(config.NewApplicationConfig(config.WithUploadLimitMB(1)))(c)
		}
		Expect(skipped(http.MethodPut, "/api/node/:id/prompt-cache/objects/:ticket")).To(BeTrue())
		Expect(skipped(http.MethodPost, "/api/node/:id/prompt-cache/tickets")).To(BeFalse())
		Expect(skipped(http.MethodPost, "/api/node/:id/heartbeat")).To(BeFalse())
	})
})
