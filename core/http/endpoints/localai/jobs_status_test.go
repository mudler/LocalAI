package localai_test

import (
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// An unknown job ID is a missing resource, not a server failure: clients
// polling a job after a restart must be able to tell the two apart.
var _ = Describe("GET /models/jobs/:uuid and /backends/jobs/:uuid", func() {
	var (
		app    *echo.Echo
		tmpDir string
	)

	BeforeEach(func() {
		app = echo.New()

		var err error
		tmpDir, err = os.MkdirTemp("", "jobs-status-test-*")
		Expect(err).NotTo(HaveOccurred())

		systemState, err := system.GetSystemState(system.WithBackendPath(tmpDir), system.WithModelPath(tmpDir))
		Expect(err).NotTo(HaveOccurred())
		appConfig := &config.ApplicationConfig{SystemState: systemState}

		gs := galleryop.NewGalleryService(appConfig, model.NewModelLoader(systemState))
		backends := CreateBackendEndpointService(nil, systemState, gs, nil)
		models := CreateModelGalleryEndpointService(appConfig, gs, nil)
		app.GET("/backends/jobs/:uuid", backends.GetOpStatusEndpoint())
		app.GET("/models/jobs/:uuid", models.GetOpStatusEndpoint())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	It("answers 404 for an unknown backend job", func() {
		rec := get("/backends/jobs/does-not-exist")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
		Expect(rec.Body.String()).To(ContainSubstring("could not find any status for ID"))
	})

	It("answers 404 for an unknown model job", func() {
		rec := get("/models/jobs/does-not-exist")
		Expect(rec.Code).To(Equal(http.StatusNotFound))
		Expect(rec.Body.String()).To(ContainSubstring("could not find any status for ID"))
	})
})
