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
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The React model pickers filter on these fields, so a failover chain must
// carry them or the web chat cannot offer it.
var _ = Describe("UI model capabilities of a failover chain", func() {
	type entry struct {
		ID           string   `json:"id"`
		Capabilities []string `json:"capabilities"`
		ContextSize  int      `json:"context_size"`
		Remote       bool     `json:"remote"`
		MCP          bool     `json:"mcp"`
		Loaded       bool     `json:"loaded"`
	}

	list := func(models map[string]string, resident ...string) map[string]entry {
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		cl := config.NewModelConfigLoader(dir)
		for name, body := range models {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte("name: "+name+"\n"+body), 0600)).To(Succeed())
		}
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		ac := config.NewApplicationConfig()
		ac.SystemState = st
		ml := model.NewModelLoader(st)
		store := model.NewInMemoryModelStore()
		for _, name := range resident {
			store.Set(name, model.NewModel(name, "", nil))
		}
		ml.SetModelStore(store)
		gs := galleryop.NewGalleryService(ac, ml)
		e := echo.New()
		routes.RegisterUIAPIRoutes(e, cl, ml, ac, gs, galleryop.NewOpCache(gs), &application.Application{}, func(next echo.HandlerFunc) echo.HandlerFunc { return next })

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/models/capabilities", nil))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var response struct {
			Data []entry `json:"data"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		got := map[string]entry{}
		for _, e := range response.Data {
			got[e.ID] = e
		}
		return got
	}

	mcp := "mcp:\n  remote: |\n    mcpServers:\n      weather:\n        url: http://weather.invalid/mcp\n"

	It("reports what every target can do", func() {
		got := list(map[string]string{
			"big":   "backend: llama-cpp\nknown_usecases: [chat, vision]\ncontext_size: 16384\n" + mcp,
			"small": "backend: llama-cpp\nknown_usecases: [chat]\ncontext_size: 8192\n" + mcp,
			"chain": "failover:\n  targets:\n    - model: big\n    - model: small\n",
		})
		Expect(got["chain"].Capabilities).To(ContainElement("FLAG_CHAT"))
		Expect(got["chain"].Capabilities).ToNot(ContainElement("FLAG_VISION"))
		Expect(got["chain"].ContextSize).To(Equal(8192))
		Expect(got["chain"].Remote).To(BeFalse())
		Expect(got["chain"].MCP).To(BeTrue())
	})

	It("is remote when any target is", func() {
		got := list(map[string]string{
			"local": "backend: llama-cpp\nknown_usecases: [chat]\n",
			"cloud": "backend: cloud-proxy\nknown_usecases: [chat]\nproxy:\n  upstream_url: https://api.example.com/v1/chat/completions\n  mode: passthrough\n  provider: openai\n",
			"chain": "failover:\n  targets:\n    - model: local\n    - model: cloud\n",
		})
		Expect(got["chain"].Capabilities).To(ContainElement("FLAG_CHAT"))
		Expect(got["chain"].Remote).To(BeTrue())
	})

	It("is loaded when the target that serves first is", func() {
		models := map[string]string{
			"first":  "backend: llama-cpp\nknown_usecases: [chat]\n",
			"second": "backend: llama-cpp\nknown_usecases: [chat]\n",
			"chain":  "failover:\n  targets:\n    - model: first\n    - model: second\n",
		}
		Expect(list(models, "first")["chain"].Loaded).To(BeTrue())
		Expect(list(models, "second")["chain"].Loaded).To(BeFalse())
	})
})
