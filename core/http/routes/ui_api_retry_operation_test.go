package routes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A model imported from a URI is installed under a name no gallery has, so
// retrying it by name can only fail. The retry route replays the request that
// was stored with the failed operation instead.
var _ = Describe("UI API retry of a failed install", func() {
	var (
		app     *echo.Echo
		tempDir string
		gs      *galleryop.GalleryService
	)

	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	BeforeEach(func() {
		var err error
		tempDir, err = os.MkdirTemp("", "retry-operation-*")
		Expect(err).NotTo(HaveOccurred())

		systemState, err := system.GetSystemState(
			system.WithBackendPath(filepath.Join(tempDir, "backends")),
			system.WithModelPath(filepath.Join(tempDir, "models")),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.MkdirAll(systemState.Backend.BackendsPath, 0o750)).To(Succeed())
		Expect(os.MkdirAll(systemState.Model.ModelsPath, 0o750)).To(Succeed())

		modelLoader := model.NewModelLoader(systemState)
		appConfig := config.NewApplicationConfig(config.WithContext(context.Background()))
		appConfig.SystemState = systemState
		appConfig.Galleries = []config.Gallery{}
		appConfig.BackendGalleries = []config.Gallery{}

		gs = galleryop.NewGalleryService(appConfig, modelLoader)
		app = echo.New()
		noopMw := func(next echo.HandlerFunc) echo.HandlerFunc { return next }
		routes.RegisterUIAPIRoutes(app, config.NewModelConfigLoader(tempDir), modelLoader, appConfig, gs, galleryop.NewOpCache(gs), nil, noopMw)
	})

	AfterEach(func() {
		os.RemoveAll(tempDir)
	})

	It("replays the stored import request under a new job", func() {
		element := gallery.ModelConfig{
			Name:  "Qwen4-35B-A3B-Q8_0",
			Files: []gallery.File{{URI: "https://example.test/q.gguf", Filename: "q.gguf"}},
		}
		gs.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			ID:                 "failed-import",
			GalleryElementName: element.Name,
			GalleryElement:     &element,
		})
		gs.UpdateStatus("failed-import", &galleryop.OpStatus{Error: errors.New("download failed"), Processed: true})

		rec := post("/api/operations/failed-import/retry")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var body map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body["jobID"]).NotTo(BeEmpty())
		Expect(body["jobID"]).NotTo(Equal("failed-import"))

		var replayed galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]
		Eventually(func() bool {
			select {
			case replayed = <-gs.ModelGalleryChannel:
				// The first op on the channel is the original, blocked in its
				// send; the retry follows.
				return replayed.ID == body["jobID"]
			case <-time.After(50 * time.Millisecond):
				return false
			}
		}, "2s", "10ms").Should(BeTrue())
		Expect(replayed.GalleryElement).NotTo(BeNil())
		Expect(replayed.GalleryElement.Files[0].URI).To(Equal("https://example.test/q.gguf"))
		Expect(replayed.Context).NotTo(BeNil())
	})

	It("answers 404 for an operation with no stored request", func() {
		rec := post("/api/operations/unknown/retry")
		Expect(rec.Code).To(Equal(http.StatusNotFound), rec.Body.String())
	})
})
