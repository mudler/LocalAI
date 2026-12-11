package routes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

// A model imported from a URI is installed under a name the importer derived,
// which is not a gallery entry. Retrying it through the gallery install route
// can only fail, so the route says so up front instead of queueing an install
// that fails again with the same words.
var _ = Describe("UI API install of a name no gallery has", func() {
	var (
		app         *echo.Echo
		tempDir     string
		galleryName string
		gs          *galleryop.GalleryService
	)
	galleryRevision := 0

	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	BeforeEach(func() {
		var err error
		tempDir, err = os.MkdirTemp("", "install-unknown-model-*")
		Expect(err).NotTo(HaveOccurred())

		systemState, err := system.GetSystemState(
			system.WithBackendPath(filepath.Join(tempDir, "backends")),
			system.WithModelPath(filepath.Join(tempDir, "models")),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.MkdirAll(systemState.Backend.BackendsPath, 0o750)).To(Succeed())
		Expect(os.MkdirAll(systemState.Model.ModelsPath, 0o750)).To(Succeed())

		out, err := yaml.Marshal([]gallery.GalleryModel{{Metadata: gallery.Metadata{Name: "known-model"}}})
		Expect(err).NotTo(HaveOccurred())
		galleryName = fmt.Sprintf("unknown-model-%d", galleryRevision)
		galleryRevision++
		galleryPath := filepath.Join(systemState.Model.ModelsPath, galleryName+".yaml")
		Expect(os.WriteFile(galleryPath, out, 0o600)).To(Succeed())

		modelLoader := model.NewModelLoader(systemState)
		appConfig := config.NewApplicationConfig(config.WithContext(context.Background()))
		appConfig.SystemState = systemState
		appConfig.Galleries = []config.Gallery{{Name: galleryName, URL: "file://" + galleryPath}}
		appConfig.BackendGalleries = []config.Gallery{}

		gs = galleryop.NewGalleryService(appConfig, modelLoader)
		app = echo.New()
		noopMw := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
		routes.RegisterUIAPIRoutes(app, config.NewModelConfigLoader(tempDir), modelLoader, appConfig, gs, galleryop.NewOpCache(gs), nil, noopMw)
	})

	AfterEach(func() {
		os.RemoveAll(tempDir)
	})

	It("answers 404 with an actionable code and queues nothing", func() {
		rec := post("/api/models/install/Qwen4-35B-A3B-Q8_0")
		Expect(rec.Code).To(Equal(http.StatusNotFound), rec.Body.String())
		var body map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body["code"]).To(Equal("model_not_in_gallery"))
		Expect(body["error"]).To(ContainSubstring("Qwen4-35B-A3B-Q8_0"))
		Expect(gs.ModelGalleryChannel).To(BeEmpty())
	})

	It("still queues a name the gallery has", func() {
		rec := post("/api/models/install/" + galleryName + "@known-model")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	})
})
