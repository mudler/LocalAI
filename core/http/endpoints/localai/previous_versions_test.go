package localai_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/previousversions"
)

type previousBackendsFake struct {
	galleryop.BackendManager
	kept []galleryop.KeptVersion
}

func (m *previousBackendsFake) IsDistributed() bool { return true }
func (m *previousBackendsFake) PreviousBackends(context.Context) ([]galleryop.KeptVersion, error) {
	return append([]galleryop.KeptVersion(nil), m.kept...), nil
}
func (m *previousBackendsFake) RollBackBackend(context.Context, *galleryop.ManagementOp[gallery.GalleryBackend, any]) ([]string, error) {
	return nil, nil
}
func (m *previousBackendsFake) ForgetPreviousBackend(context.Context, string) error {
	return &galleryop.NodesAwayError{Nodes: []string{"node-b"}}
}
func (m *previousBackendsFake) ReleaseBackendHold(context.Context, string) error {
	return gallery.ErrBackendNotFound
}

var _ = Describe("Previous version endpoints", func() {
	var e *echo.Echo

	BeforeEach(func() {
		cfg := &config.ApplicationConfig{KeepPreviousVersions: true}
		one := func(name, state string) galleryop.KeptVersion {
			return galleryop.KeptVersion{Kind: galleryop.ChangeBackend, PreviousVersion: gallery.PreviousVersion{Name: name, Version: "1.0"},
				Nodes: []galleryop.KeptNode{{NodeName: "node-a", State: state}}}
		}
		g := galleryop.NewGalleryService(cfg, nil)
		g.SetBackendManager(&previousBackendsFake{kept: []galleryop.KeptVersion{one("ready", galleryop.KeptReady), one("none", galleryop.KeptNone)}})
		svc := &previousversions.Service{Gallery: g, Config: cfg}
		e = echo.New()
		e.GET("/api/previous-versions", localai.ListPreviousVersionsEndpoint(svc))
		e.DELETE("/api/previous-versions/:kind/:name", localai.DeletePreviousVersionEndpoint(svc))
		e.POST("/api/previous-versions/:kind/:name/rollback", localai.RollBackEndpoint(svc))
		e.POST("/api/backends/release-hold/:name", localai.ReleaseBackendHoldEndpoint(svc))
	})

	DescribeTable("answers", func(method, path string, code int, body string) {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		Expect(rec.Code).To(Equal(code), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring(body))
	},
		Entry("the list with the server's verdict", http.MethodGet, "/api/previous-versions", http.StatusOK, `"available":true`),
		Entry("the operation of a roll back", http.MethodPost, "/api/previous-versions/backend/ready/rollback", http.StatusOK, `"jobID"`),
		Entry("why a roll back cannot work now", http.MethodPost, "/api/previous-versions/backend/none/rollback", http.StatusConflict, `"code":"no_node"`),
		Entry("that nothing is kept", http.MethodPost, "/api/previous-versions/backend/gone/rollback", http.StatusNotFound, `"code":"no_previous"`),
		Entry("an unknown kind", http.MethodPost, "/api/previous-versions/addon/x/rollback", http.StatusBadRequest, `"error"`),
		Entry("the nodes a delete did not reach", http.MethodDelete, "/api/previous-versions/backend/ready", http.StatusOK, "node-b"),
		Entry("a hold on a backend that is not installed", http.MethodPost, "/api/backends/release-hold/gone", http.StatusNotFound, "not installed"),
	)
})
