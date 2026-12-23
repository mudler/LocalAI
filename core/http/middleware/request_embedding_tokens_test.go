package middleware_test

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SetOpenAIRequest embeddings input of token ids", func() {
	var (
		app      *echo.Echo
		modelDir string
		captured *config.ModelConfig
	)

	BeforeEach(func() {
		var err error
		modelDir, err = os.MkdirTemp("", "localai-test-models-*")
		Expect(err).ToNot(HaveOccurred())
		cfg := "name: test-model\nbackend: llama-cpp\nembeddings: true\n"
		Expect(os.WriteFile(filepath.Join(modelDir, "test-model.yaml"), []byte(cfg), 0644)).To(Succeed())

		ss := &system.SystemState{Model: system.Model{ModelsPath: modelDir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		re := NewRequestExtractor(config.NewModelConfigLoader(modelDir), model.NewModelLoader(ss), appConfig)

		captured = nil
		app = echo.New()
		app.POST("/v1/embeddings",
			func(c echo.Context) error {
				captured, _ = c.Get(CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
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

	AfterEach(func() {
		_ = os.RemoveAll(modelDir)
	})

	It("embeds an array of token ids as one input", func() {
		rec := postJSON(app, "/v1/embeddings", `{"model":"test-model","input":[15339,1917]}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(captured).ToNot(BeNil())
		Expect(captured.InputToken).To(Equal([][]int{{15339, 1917}}))
		Expect(captured.InputStrings).To(BeEmpty())
	})

	It("still embeds each array of an array of token arrays", func() {
		rec := postJSON(app, "/v1/embeddings", `{"model":"test-model","input":[[1,2],[3]]}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(captured).ToNot(BeNil())
		Expect(captured.InputToken).To(Equal([][]int{{1, 2}, {3}}))
	})

	It("still embeds each string of an array of strings", func() {
		rec := postJSON(app, "/v1/embeddings", `{"model":"test-model","input":["a","b"]}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(captured).ToNot(BeNil())
		Expect(captured.InputStrings).To(Equal([]string{"a", "b"}))
		Expect(captured.InputToken).To(BeEmpty())
	})
})
