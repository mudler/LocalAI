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
		served    *schema.OpenAIRequest
	)

	BeforeEach(func() {
		baseDir = GinkgoT().TempDir()
		modelsDir = filepath.Join(baseDir, "models")
		Expect(os.MkdirAll(filepath.Join(modelsDir, "team"), 0o755)).To(Succeed())
		served = nil

		ss := &system.SystemState{Model: system.Model{ModelsPath: modelsDir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		mcl = config.NewModelConfigLoader(modelsDir)
		re := NewRequestExtractor(mcl, model.NewModelLoader(ss), appConfig)
		app = echo.New()
		app.POST("/v1/chat/completions",
			func(c echo.Context) error {
				served, _ = c.Get(CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest)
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

	Describe("inline media", func() {
		part := func(kind, value string) string {
			if kind == "input_audio" {
				return `[{"type":"input_audio","input_audio":{"data":"` + value + `","format":"wav"}}]`
			}
			return `[{"type":"` + kind + `","` + kind + `":{"url":"data:image/png;base64,` + value + `"}}]`
		}
		BeforeEach(func() { writeConfig(filepath.Join(modelsDir, "m.yaml"), "m") })

		DescribeTable("refuses media that is not base64", func(kind string) {
			file := filepath.Join(baseDir, "file.txt")
			Expect(os.WriteFile(file, []byte("content"), 0o600)).To(Succeed())
			for _, value := range []string{file, "/srv/data/ab"} {
				rec := post("m", part(kind, value))
				Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
				Expect(served).To(BeNil())
			}
		},
			Entry("image", "image_url"),
			Entry("video", "video_url"),
			Entry("audio URL", "audio_url"),
			Entry("input audio", "input_audio"),
		)

		It("passes valid media on as standard base64", func() {
			Expect(post("m", part("image_url", "iVBORw0KGgo")).Code).To(Equal(http.StatusOK))
			Expect(served.Messages[0].StringImages).To(Equal([]string{"iVBORw0KGgo="}))
			for _, value := range []string{"UklGRg==", "data:audio/wav;base64,UklGRg"} {
				Expect(post("m", part("input_audio", value)).Code).To(Equal(http.StatusOK))
				Expect(served.Messages[0].StringAudios).To(Equal([]string{"UklGRg=="}))
			}
		})
	})
})
