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

var _ = Describe("SetOpenAIRequest repeat_last_n", func() {
	var (
		app      *echo.Echo
		modelDir string
		captured *config.ModelConfig
	)

	BeforeEach(func() {
		var err error
		modelDir, err = os.MkdirTemp("", "localai-test-models-*")
		Expect(err).ToNot(HaveOccurred())
		cfg := "name: test-model\nbackend: llama-cpp\nparameters:\n  repeat_last_n: 64\n"
		Expect(os.WriteFile(filepath.Join(modelDir, "test-model.yaml"), []byte(cfg), 0644)).To(Succeed())
		defaultCfg := "name: test-model-default\nbackend: llama-cpp\n"
		Expect(os.WriteFile(filepath.Join(modelDir, "test-model-default.yaml"), []byte(defaultCfg), 0644)).To(Succeed())

		ss := &system.SystemState{Model: system.Model{ModelsPath: modelDir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		re := NewRequestExtractor(config.NewModelConfigLoader(modelDir), model.NewModelLoader(ss), appConfig)

		captured = nil
		app = echo.New()
		app.POST("/v1/chat/completions",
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

	It("uses the repeat_last_n of the request", func() {
		rec := postJSON(app, "/v1/chat/completions",
			`{"model":"test-model","messages":[{"role":"user","content":"hi"}],"repeat_last_n":256}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(captured).ToNot(BeNil())
		Expect(captured.RepeatLastN).To(Equal(256))
	})

	It("keeps the repeat_last_n of the model when the request has none", func() {
		rec := postJSON(app, "/v1/chat/completions",
			`{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(captured).ToNot(BeNil())
		Expect(captured.RepeatLastN).To(Equal(64))
	})

	Context("when the model YAML omits repeat_last_n", func() {
		It("defaults repeat_last_n to 64 so penalties apply", func() {
			rec := postJSON(app, "/v1/chat/completions",
				`{"model":"test-model-default","messages":[{"role":"user","content":"hi"}],"frequency_penalty":2,"presence_penalty":-2}`)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(captured).ToNot(BeNil())
			Expect(captured.RepeatLastN).To(Equal(64))
			Expect(captured.FrequencyPenalty).To(Equal(2.0))
			Expect(captured.PresencePenalty).To(Equal(-2.0))
		})

		It("honors an explicit positive repeat_last_n in the request", func() {
			rec := postJSON(app, "/v1/chat/completions",
				`{"model":"test-model-default","messages":[{"role":"user","content":"hi"}],"repeat_last_n":256}`)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(captured).ToNot(BeNil())
			Expect(captured.RepeatLastN).To(Equal(256))
		})

		It("honors an explicit negative repeat_last_n in the request", func() {
			rec := postJSON(app, "/v1/chat/completions",
				`{"model":"test-model-default","messages":[{"role":"user","content":"hi"}],"repeat_last_n":-1}`)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(captured).ToNot(BeNil())
			Expect(captured.RepeatLastN).To(Equal(-1))
		})
	})
})
