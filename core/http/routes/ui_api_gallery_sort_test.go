package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The listing is served from the cached gallery. Sorting one response must
// not reorder the cache, or every later listing comes back in the order the
// last client asked for instead of the gallery's own.
var _ = Describe("Model gallery listing sort", func() {
	var (
		app         *echo.Echo
		modelsDir   string
		indexServer *httptest.Server
	)

	BeforeEach(func() {
		gallery.ResetGalleryModelCache()

		var err error
		modelsDir, err = os.MkdirTemp("", "ui-api-sort-test-*")
		Expect(err).NotTo(HaveOccurred())

		index := `
- name: charlie
  description: third by name, first in the gallery
- name: alpha
  description: first by name
- name: bravo
  description: second by name
`
		indexServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(index))
		}))

		systemState, err := system.GetSystemState(system.WithModelPath(modelsDir))
		Expect(err).NotTo(HaveOccurred())

		appConfig := &config.ApplicationConfig{
			Galleries:   []config.Gallery{{Name: "test", URL: indexServer.URL + "/index.yaml"}},
			SystemState: systemState,
		}

		galleryService := galleryop.NewGalleryService(appConfig, nil)
		app = echo.New()
		routes.RegisterUIAPIRoutes(app, config.NewModelConfigLoader(modelsDir), model.NewModelLoader(systemState), appConfig,
			galleryService, galleryop.NewOpCache(galleryService), &application.Application{},
			func(next echo.HandlerFunc) echo.HandlerFunc { return next })
	})

	AfterEach(func() {
		indexServer.Close()
		gallery.ResetGalleryModelCache()
		Expect(os.RemoveAll(modelsDir)).To(Succeed())
	})

	names := func(path string) []string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
		var body struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		out := make([]string, 0, len(body.Models))
		for _, m := range body.Models {
			out = append(out, m.Name)
		}
		return out
	}

	It("keeps the gallery order for a listing after a sorted one", func() {
		Expect(names("/api/models?items=100")).To(Equal([]string{"charlie", "alpha", "bravo"}))

		Expect(names("/api/models?items=100&sort=name&order=asc")).To(Equal([]string{"alpha", "bravo", "charlie"}))

		Expect(names("/api/models?items=100")).To(Equal([]string{"charlie", "alpha", "bravo"}),
			"a sorted listing reordered the cached gallery")
	})
})
