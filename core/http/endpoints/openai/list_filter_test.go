package openai

import (
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ListModelsEndpoint filter", func() {
	It("answers 400 for a filter that is not a valid regular expression", func() {
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		ml := model.NewModelLoader(st)
		bcl := config.NewModelConfigLoader(dir)

		for _, f := range []string{"c++", "llama("} {
			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/v1/models?filter="+url.QueryEscape(f), nil)
			c := e.NewContext(req, httptest.NewRecorder())
			err := ListModelsEndpoint(bcl, ml, config.NewApplicationConfig())(c)
			Expect(err).To(HaveOccurred(), f)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), "%s: %T %v", f, err, err)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), f)
		}
	})
})
