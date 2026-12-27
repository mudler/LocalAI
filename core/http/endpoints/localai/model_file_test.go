package localai_test

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("InstallModelFileEndpoint", func() {
	post := func(body string) *httptest.ResponseRecorder {
		st, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/api/models/files", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		Expect(InstallModelFileEndpoint(&config.ApplicationConfig{SystemState: st})(e.NewContext(req, rec))).To(Succeed())
		return rec
	}

	DescribeTable("answers 400 for a request that is refused before any download",
		func(body string) {
			Expect(post(body).Code).To(Equal(http.StatusBadRequest))
		},
		Entry("http uri", `{"uri":"http://example.com/a.safetensors","path":"a.safetensors"}`),
		Entry("absolute path", `{"uri":"https://example.com/a.safetensors","path":"/etc/a.safetensors"}`),
		Entry("parent segment", `{"uri":"https://example.com/a.safetensors","path":"../a.safetensors"}`),
		Entry("config file", `{"uri":"https://example.com/a.yaml","path":"a.yaml"}`),
		Entry("loopback host", `{"uri":"https://127.0.0.1/a.safetensors","path":"a.safetensors"}`),
		Entry("missing uri", `{"path":"a.safetensors"}`),
	)
})
