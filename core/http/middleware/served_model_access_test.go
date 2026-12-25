//go:build auth

package middleware_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// The model that is authorised and counted is the model that is served,
// however the request names it.
var _ = Describe("Served model access", func() {
	var (
		modelDir string
		db       *gorm.DB
		user     *auth.User
		app      *echo.Echo
	)

	BeforeEach(func() {
		var err error
		modelDir, err = os.MkdirTemp("", "served-access-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, modelDir)
		writeCandidate(modelDir, "a-big")
		writeCandidate(modelDir, "small")

		appConfig := &config.ApplicationConfig{
			Context:     context.Background(),
			SystemState: &system.SystemState{Model: system.Model{ModelsPath: modelDir}},
		}
		loader := config.NewModelConfigLoader(modelDir)
		Expect(loader.LoadModelConfigsFromPath(modelDir)).To(Succeed())
		re := NewRequestExtractor(loader, model.NewModelLoader(appConfig.SystemState), appConfig)

		db, err = auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		user = &auth.User{ID: "served-" + CurrentSpecReport().LeafNodeText, Role: auth.RoleUser, Status: auth.StatusActive, Subject: "served"}
		Expect(db.Create(user).Error).To(Succeed())

		app = echo.New()
		app.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				c.Set("auth_user", user)
				return next(c)
			}
		})
		app.Use(auth.RequireModelAccess(db))
		app.Use(auth.RequireQuota(db))

		route := func(pattern string, input func() schema.LocalAIRequest) {
			app.POST(pattern, func(c echo.Context) error {
				served := c.Get(CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(schema.LocalAIRequest)
				return c.String(http.StatusOK, "served:"+served.ModelName(nil))
			},
				re.BuildFilteredFirstAvailableDefaultModel(config.NoFilterFn),
				re.SetModelAndConfig(input))
		}
		openAI := func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }
		route("/v1/chat/completions", openAI)
		route("/v1/engines/:model/completions", openAI)
		route("/v1/images/inpainting", openAI)
		route("/v1/messages", func() schema.LocalAIRequest { return new(schema.AnthropicRequest) })
		route("/api/chat", func() schema.LocalAIRequest { return new(schema.OllamaChatRequest) })
		route("/v1/rerank", func() schema.LocalAIRequest { return new(schema.JINARerankRequest) })
		route("/v1/text-to-speech/:voice-id", func() schema.LocalAIRequest { return new(schema.ElevenLabsTTSRequest) })
	})

	allowOnly := func(models ...string) {
		Expect(auth.UpdateModelAllowlist(db, user.ID, auth.ModelAllowlist{Enabled: true, Models: models})).To(Succeed())
	}
	limit := func(model string, requests int64) {
		_, err := auth.CreateOrUpdateQuotaRule(db, user.ID, model, &requests, nil, 3600)
		Expect(err).ToNot(HaveOccurred())
	}
	send := func(target, contentType, body string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set(echo.HeaderContentType, contentType)
		}
		if len(header) == 2 {
			req.Header.Set(header[0], header[1])
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	form := func(value string) (string, string) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		Expect(w.WriteField("model", value)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		return w.FormDataContentType(), b.String()
	}

	DescribeTable("refuses a model outside the allowlist",
		func(target, contentType, body string) {
			allowOnly("small")
			rec := send(target, contentType, body)
			Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		},
		Entry("body, with an allowed query", "/v1/chat/completions?model=small", "application/json", `{"model":"a-big"}`),
		Entry("query only", "/v1/chat/completions?model=a-big", "application/json", `{}`),
		Entry("body, with an allowed path", "/v1/engines/small/completions", "application/json", `{"model":"a-big"}`),
		Entry("Anthropic body", "/v1/messages?model=small", "application/json", `{"model":"a-big"}`),
		Entry("Ollama body", "/api/chat?model=small", "application/json", `{"model":"a-big"}`),
		Entry("rerank body", "/v1/rerank?model=small", "application/json", `{"model":"a-big"}`),
		Entry("urlencoded body", "/v1/chat/completions?model=small", "application/x-www-form-urlencoded", `model=a-big`),
		Entry("XML body", "/v1/chat/completions?model=small", "application/xml", `<r><Model>a-big</Model></r>`),
		Entry("data after the JSON value", "/v1/chat/completions", "application/json", `{"model":"a-big"} x`),
		Entry("model_id field", "/v1/text-to-speech/v", "application/json", `{"model_id":"a-big"}`),
		Entry("default model", "/v1/chat/completions", "application/json", `{}`),
	)

	It("refuses a multipart body model with an allowed query", func() {
		allowOnly("small")
		ct, body := form("a-big")
		Expect(send("/v1/images/inpainting?model=small", ct, body).Code).To(Equal(http.StatusForbidden))
	})

	It("refuses a model taken from the bearer token", func() {
		allowOnly("small")
		rec := send("/v1/chat/completions", "application/json", `{}`, "Authorization", "Bearer a-big")
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
	})

	DescribeTable("serves an allowed model",
		func(target, contentType, body string) {
			allowOnly("small")
			rec := send(target, contentType, body)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(rec.Body.String()).To(Equal("served:small"))
		},
		Entry("named by the query only", "/v1/chat/completions?model=small", "application/json", `{}`),
		Entry("named by the query with no body", "/v1/chat/completions?model=small", "", ""),
		Entry("named by the body only", "/v1/chat/completions", "application/json", `{"model":"small"}`),
		Entry("named by both", "/v1/chat/completions?model=small", "application/json", `{"model":"small"}`),
		Entry("named by the path", "/v1/engines/small/completions", "application/json", `{}`),
	)

	DescribeTable("applies the quota of the served model",
		func(target, contentType, body string) {
			limit("a-big", 0)
			rec := send(target, contentType, body)
			Expect(rec.Code).To(Equal(http.StatusTooManyRequests), rec.Body.String())
			Expect(rec.Header().Get("Retry-After")).NotTo(BeEmpty())
		},
		Entry("body, with another query", "/v1/chat/completions?model=small", "application/json", `{"model":"a-big"}`),
		Entry("XML body", "/v1/chat/completions?model=small", "application/xml", `<r><Model>a-big</Model></r>`),
		Entry("model_id field", "/v1/text-to-speech/v", "application/json", `{"model_id":"a-big"}`),
		Entry("default model", "/v1/chat/completions", "application/json", `{}`),
	)

	It("does not apply the quota of a model that is only in the query", func() {
		limit("a-big", 0)
		rec := send("/v1/chat/completions?model=a-big", "application/json", `{"model":"small"}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	})

	It("counts a request once", func() {
		limit("small", 2)
		for range 2 {
			Expect(send("/v1/chat/completions", "application/json", `{"model":"small"}`).Code).To(Equal(http.StatusOK))
		}
	})

	It("does not restrict an admin", func() {
		allowOnly("small")
		user.Role = auth.RoleAdmin
		Expect(send("/v1/chat/completions?model=small", "application/json", `{"model":"a-big"}`).Body.String()).To(Equal("served:a-big"))
	})
})
