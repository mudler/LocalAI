package openai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("cloud-proxy passthrough request body", func() {
	// forwarded sends a request through the real request middleware and
	// returns the body the passthrough would put on the wire.
	forwarded := func(request string) map[string]any {
		modelsDir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(modelsDir, "remote.yaml"),
			[]byte("name: remote\nbackend: cloud-proxy\n"), 0o600)).To(Succeed())
		ss := &system.SystemState{Model: system.Model{ModelsPath: modelsDir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		re := middleware.NewRequestExtractor(config.NewModelConfigLoader(modelsDir), model.NewModelLoader(ss), appConfig)

		var body []byte
		app := echo.New()
		app.POST("/v1/chat/completions",
			func(c echo.Context) error {
				input := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest)
				var err error
				body, err = cloudProxyPassthroughBody(input)
				if err != nil {
					return err
				}
				return c.NoContent(http.StatusOK)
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

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(request))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		var out map[string]any
		Expect(json.Unmarshal(body, &out)).To(Succeed())
		return out
	}

	const lookup = `{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}`

	It("does not add the legacy function fields to a tools request", func() {
		out := forwarded(`{"model":"remote","messages":[{"role":"user","content":"hi"}],"tools":[` + lookup + `],"tool_choice":"required"}`)

		Expect(out).To(HaveKey("tools"))
		Expect(out).To(HaveKeyWithValue("tool_choice", "required"))
		Expect(out).NotTo(HaveKey("functions"))
		Expect(out).NotTo(HaveKey("function_call"))
		Expect(out).NotTo(HaveKey("logprobs"))
	})

	It("does not add function_call for a tool_choice naming one tool", func() {
		out := forwarded(`{"model":"remote","messages":[{"role":"user","content":"hi"}],"tools":[` + lookup + `],"tool_choice":{"type":"function","function":{"name":"lookup"}}}`)

		Expect(out).To(HaveKey("tool_choice"))
		Expect(out).NotTo(HaveKey("function_call"))
	})

	It("keeps the legacy fields a client sent itself", func() {
		out := forwarded(`{"model":"remote","messages":[{"role":"user","content":"hi"}],"functions":[{"name":"old"}],"function_call":"auto","logprobs":true}`)

		Expect(out["functions"]).To(HaveLen(1))
		Expect(out).To(HaveKeyWithValue("function_call", "auto"))
		Expect(out).To(HaveKeyWithValue("logprobs", true))
	})
})
