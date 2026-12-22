package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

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

var _ = Describe("The original config in GET /api/models/edit/:name", func() {
	const onDisk = "name: m\nbackend: llama-cpp\ncontext_size: 1\npinned: true\n"

	get := func(sidecar *gallery.ModelConfig) map[string]any {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "m.yaml"), []byte(onDisk), 0o600)).To(Succeed())
		if sidecar != nil {
			Expect(gallery.WriteSidecar(dir, "m", sidecar)).To(Succeed())
		}
		st, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		ac := config.NewApplicationConfig()
		ac.SystemState = st
		ml := model.NewModelLoader(st)
		gs := galleryop.NewGalleryService(ac, ml)
		e := echo.New()
		routes.RegisterUIAPIRoutes(e, cl, ml, ac, gs, galleryop.NewOpCache(gs), &application.Application{}, func(next echo.HandlerFunc) echo.HandlerFunc { return next })
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/models/edit/m", nil))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var got map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &got)).To(Succeed())
		return got
	}

	It("comes with the config on disk", func() {
		got := get(&gallery.ModelConfig{Version: gallery.SidecarVersion, Origin: &gallery.Origin{ConfigYAML: "name: m\ncontext_size: 4096\n"}})
		Expect(got).To(HaveKeyWithValue("config", onDisk))
		Expect(got["original_config"]).To(MatchYAML("{name: m, context_size: 4096, pinned: true}"))
		Expect(got).ToNot(HaveKey("original_config_missing"))
	})

	It("is replaced by the reason when there is none, and the config still arrives", func() {
		got := get(nil)
		Expect(got).To(Equal(map[string]any{"config": onDisk, "name": "m", "original_config_missing": "no-record"}))
	})
})
