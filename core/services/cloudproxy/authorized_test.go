// SPDX-License-Identifier: MIT
package cloudproxy

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Cloud authorization", func() {
	It("reports a missing connection before sending any request upstream", func() {
		svc, err := modelauth.New(nil, GinkgoT().TempDir(), func(context.Context) ([]byte, error) { return make([]byte, 32), nil })
		Expect(err).NotTo(HaveOccurred())
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		var cfg config.ModelConfig
		cfg.Name, cfg.Backend = "my-model", model.CloudProxyBackend
		cfg.Proxy.OAuth, cfg.Proxy.UpstreamModel = "openai", "example"
		handler := WithAuthorization(svc)(func(c echo.Context) error { return AuthorizedChat(c, &cfg, nil, nil, nil) })
		Expect(handler(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusPreconditionRequired))
		Expect(rec.Header().Get(model.CloudAuthorizationHeader)).To(Equal(cfg.Name))
		Expect(rec.Body.String()).To(ContainSubstring("cloud_authorization"))
	})
})
