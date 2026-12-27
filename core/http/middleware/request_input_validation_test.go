package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("chat request input validation", func() {
	var (
		app       *echo.Echo
		mcl       *config.ModelConfigLoader
		baseDir   string
		modelsDir string
	)

	BeforeEach(func() {
		baseDir = GinkgoT().TempDir()
		modelsDir = filepath.Join(baseDir, "models")
		Expect(os.MkdirAll(filepath.Join(modelsDir, "team"), 0o755)).To(Succeed())

		ss := &system.SystemState{Model: system.Model{ModelsPath: modelsDir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		mcl = config.NewModelConfigLoader(modelsDir)
		re := NewRequestExtractor(mcl, model.NewModelLoader(ss), appConfig)
		app = echo.New()
		app.POST("/v1/chat/completions",
			func(c echo.Context) error {
				return c.String(http.StatusOK, "ok")
			},
			re.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }),
			func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					if err := re.SetOpenAIRequest(c); err != nil {
						return err
					}
					return next(c)
				}
			},
		)
	})

	post := func(model, content string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":`+content+`}]}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	writeConfig := func(path, name string) {
		Expect(os.WriteFile(path, []byte("name: "+name+"\nbackend: llama-cpp\n"), 0o600)).To(Succeed())
	}

	Describe("the model name", func() {
		DescribeTable("refuses a name that leaves the models directory", func(name string) {
			Expect(os.MkdirAll(filepath.Join(baseDir, "outside"), 0o755)).To(Succeed())
			writeConfig(filepath.Join(baseDir, "outside", "other.yaml"), "planted")

			rec := post(name, `"hi"`)
			Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
			Expect(rec.Body.String()).To(ContainSubstring("invalid model name"))
			_, exists := mcl.GetModelConfig("planted")
			Expect(exists).To(BeFalse())
		},
			Entry("parent", "../outside/other"),
			Entry("parent after a directory", "team/../../outside/other"),
			Entry("absolute", "/outside/other"),
		)

		It("keeps names inside the models directory working", func() {
			writeConfig(filepath.Join(modelsDir, "team", "nested.yaml"), "team/nested")
			writeConfig(filepath.Join(modelsDir, "qwen:7b.yaml"), "qwen:7b")
			for _, name := range []string{"stabilityai/sd-turbo", "team/nested", "qwen:7b", "qwen:7b:latest"} {
				rec := post(name, `"hi"`)
				Expect(rec.Code).To(Equal(http.StatusOK), name+": "+rec.Body.String())
			}
			_, exists := mcl.GetModelConfig("team/nested")
			Expect(exists).To(BeTrue())
		})
	})
})
