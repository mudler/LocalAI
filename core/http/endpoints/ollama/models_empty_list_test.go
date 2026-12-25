package ollama_test

import (
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/ollama"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Ollama list endpoints with no models", func() {
	var (
		e      *echo.Echo
		tmpDir string
		bcl    *config.ModelConfigLoader
		ml     *model.ModelLoader
	)

	BeforeEach(func() {
		e = echo.New()
		var err error
		tmpDir, err = os.MkdirTemp("", "ollama-empty-list-*")
		Expect(err).ToNot(HaveOccurred())

		systemState, err := system.GetSystemState(system.WithModelPath(tmpDir))
		Expect(err).ToNot(HaveOccurred())
		ml = model.NewModelLoader(systemState)
		bcl = config.NewModelConfigLoader(tmpDir)
	})

	AfterEach(func() {
		_ = os.RemoveAll(tmpDir)
	})

	It("returns an empty models array from /api/tags", func() {
		req := httptest.NewRequest(http.MethodGet, "/api/tags", nil)
		rec := httptest.NewRecorder()
		Expect(ollama.ListModelsEndpoint(bcl, ml)(e.NewContext(req, rec))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"models":[]}`))
	})

	It("returns an empty models array from /api/ps when nothing is loaded", func() {
		req := httptest.NewRequest(http.MethodGet, "/api/ps", nil)
		rec := httptest.NewRecorder()
		Expect(ollama.ListRunningEndpoint(bcl, ml)(e.NewContext(req, rec))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"models":[]}`))
	})
})
