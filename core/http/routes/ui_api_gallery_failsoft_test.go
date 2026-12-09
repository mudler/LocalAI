package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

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

// One gallery that cannot be read must not turn the listing into a 500: the
// readable galleries are served and the failed one is named in `warnings`.
var _ = Describe("Gallery listing with one failing source", func() {
	var (
		app    *echo.Echo
		srv    *httptest.Server
		dir    string
		secret = "s3cr3t-token"
	)

	BeforeEach(func() {
		gallery.ResetGalleryModelCache()
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/models.yaml":
				_, _ = w.Write([]byte("- name: good-model\n  overrides:\n    backend: llama-cpp\n"))
			case "/backends.yaml":
				_, _ = w.Write([]byte("- name: good-backend\n  capabilities:\n    default: good-backend-cpu\n"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		var err error
		dir, err = os.MkdirTemp("", "ui-api-failsoft-*")
		Expect(err).NotTo(HaveOccurred())
		st, err := system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(dir), system.WithBackendSystemPath(dir))
		Expect(err).NotTo(HaveOccurred())
		appConfig := &config.ApplicationConfig{
			Galleries: []config.Gallery{
				{Name: "good", URL: srv.URL + "/models.yaml"},
				{Name: "broken-models", URL: srv.URL + "/gone.yaml?token=" + secret},
			},
			BackendGalleries: []config.Gallery{
				{Name: "good-b", URL: srv.URL + "/backends.yaml"},
				{Name: "broken-backends", URL: srv.URL + "/gone.yaml?token=" + secret},
			},
			SystemState: st,
		}
		svc := galleryop.NewGalleryService(appConfig, nil)
		app = echo.New()
		routes.RegisterUIAPIRoutes(app, config.NewModelConfigLoader(dir), model.NewModelLoader(st), appConfig,
			svc, galleryop.NewOpCache(svc), &application.Application{},
			func(next echo.HandlerFunc) echo.HandlerFunc { return next })
	})

	AfterEach(func() {
		srv.Close()
		gallery.ResetGalleryModelCache()
		Expect(os.RemoveAll(dir)).To(Succeed())
	})

	for _, tc := range []struct{ path, key, name, failed string }{
		{"/api/models?items=100", "models", "good-model", "broken-models"},
		{"/api/backends?items=100", "backends", "good-backend", "broken-backends"},
	} {
		tc := tc
		It("answers 200 with warnings on "+tc.path, func() {
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			var body struct {
				Items    []map[string]any    `json:"-"`
				Warnings []map[string]string `json:"warnings"`
			}
			Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
			// The warnings carry names and reasons only. The page's own
			// `repositories` field is the configured list and is not under test.
			raw, err := json.Marshal(body.Warnings)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).NotTo(ContainSubstring(secret))
			Expect(body.Warnings).To(HaveLen(1))
			Expect(body.Warnings[0]["source"]).To(Equal(tc.failed))
			Expect(body.Warnings[0]["reason"]).NotTo(BeEmpty())
			Expect(strings.Contains(body.Warnings[0]["reason"], "http")).To(BeFalse())
			Expect(rec.Body.String()).To(ContainSubstring(tc.name))
		})
	}
})
