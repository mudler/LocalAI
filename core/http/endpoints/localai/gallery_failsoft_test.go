package localai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The bare-array listings answer 200 when one gallery fails and report the
// failed source in a header, keeping the body shape clients already parse.
var _ = Describe("Gallery listing endpoints with one failing source", func() {
	var (
		srv   *httptest.Server
		st    *system.SystemState
		dir   string
		galls []config.Gallery
	)

	BeforeEach(func() {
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
		dir, err = os.MkdirTemp("", "endpoint-failsoft-*")
		Expect(err).NotTo(HaveOccurred())
		st, err = system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(dir), system.WithBackendSystemPath(dir))
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		srv.Close()
		Expect(os.RemoveAll(dir)).To(Succeed())
	})

	run := func(h echo.HandlerFunc) *httptest.ResponseRecorder {
		e := echo.New()
		e.GET("/x", h)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		return rec
	}

	expectWarning := func(rec *httptest.ResponseRecorder, name string) {
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var w []map[string]string
		Expect(json.Unmarshal([]byte(rec.Header().Get(GalleryWarningsHeader)), &w)).To(Succeed())
		Expect(w).To(HaveLen(1))
		Expect(w[0]["source"]).To(Equal(name))
		Expect(rec.Header().Get(GalleryWarningsHeader)).NotTo(ContainSubstring("http"))
	}

	It("models/available answers 200 and names the failed source", func() {
		galls = []config.Gallery{{Name: "good", URL: srv.URL + "/models.yaml"}, {Name: "broken", URL: srv.URL + "/gone.yaml"}}
		svc := CreateModelGalleryEndpointService(&config.ApplicationConfig{Galleries: galls, SystemState: st}, nil, nil)
		rec := run(svc.ListModelFromGalleryEndpoint(st))
		expectWarning(rec, "broken")
		Expect(rec.Body.String()).To(ContainSubstring("good-model"))
	})

	It("backends/available answers 200 and names the failed source", func() {
		galls = []config.Gallery{{Name: "good", URL: srv.URL + "/backends.yaml"}, {Name: "broken", URL: srv.URL + "/gone.yaml"}}
		svc := CreateBackendEndpointService(galls, st, nil, nil)
		rec := run(svc.ListAvailableBackendsEndpoint(st, nil, nil))
		expectWarning(rec, "broken")
		Expect(rec.Body.String()).To(ContainSubstring("good-backend"))
	})

	It("answers an error when every source fails", func() {
		galls = []config.Gallery{{Name: "broken", URL: srv.URL + "/gone.yaml"}}
		svc := CreateBackendEndpointService(galls, st, nil, nil)
		rec := run(svc.ListAvailableBackendsEndpoint(st, nil, nil))
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
	})
})
