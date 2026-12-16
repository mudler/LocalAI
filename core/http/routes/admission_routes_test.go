// SPDX-License-Identifier: MIT
package routes_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Every inference route must enforce the model's limits.max_concurrent.
// The test holds the only slot of a model with max_concurrent: 1 and
// expects each route to refuse the next request with 429 before any
// handler or backend runs.
var _ = Describe("Per-model admission control on inference routes", func() {
	const (
		modelName    = "busy-model"
		upscalerName = "busy-upscaler"
	)

	var (
		e   *echo.Echo
		app *application.Application
	)

	BeforeEach(func() {
		root := GinkgoT().TempDir()
		var err error
		app, err = application.New(
			config.WithDataPath(root),
			config.WithGeneratedContentDir(root),
			config.WithSystemState(&system.SystemState{Model: system.Model{ModelsPath: root}, Backend: system.Backend{BackendsPath: root}}),
		)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(app.Shutdown()).To(Succeed()) })

		limits := config.LimitsConfig{MaxConcurrent: 1, RetryAfterSeconds: 7}
		// The upscale chain checks the usecase of a named model, and a model
		// that declares upscale serves nothing else, so it gets its own.
		configs := []config.ModelConfig{
			{Name: modelName, Backend: "llama-cpp", Limits: limits},
			{Name: upscalerName, Backend: "stablediffusion-ggml", KnownUsecaseStrings: []string{"FLAG_UPSCALE"}, Limits: limits},
			{Name: "free-model", Backend: "llama-cpp"},
		}
		for i := range configs {
			configs[i].SetDefaults()
			configs[i].Model = configs[i].Name
		}
		app.ModelConfigLoader().ReplaceModelConfigs(configs)

		e = echo.New()
		re := middleware.NewRequestExtractor(app.ModelConfigLoader(), app.ModelLoader(), app.ApplicationConfig())
		routes.RegisterOpenAIRoutes(e, re, app)
		routes.RegisterOpenResponsesRoutes(e, re, app)

		for _, name := range []string{modelName, upscalerName} {
			release, ok := app.AdmissionLimiter().Acquire(name, 1)
			Expect(ok).To(BeTrue())
			DeferCleanup(release)
		}
	})

	jsonRequest := func(path, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		return req
	}

	multipartRequest := func(path, model, fileField string) *http.Request {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		Expect(form.WriteField("model", model)).To(Succeed())
		file, err := form.CreateFormFile(fileField, "input.bin")
		Expect(err).NotTo(HaveOccurred())
		_, err = file.Write([]byte("DATA"))
		Expect(err).NotTo(HaveOccurred())
		Expect(form.Close()).To(Succeed())
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set(echo.HeaderContentType, form.FormDataContentType())
		return req
	}

	expectRejected := func(req *http.Request) {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusTooManyRequests), "%s: %s", req.URL.Path, rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring("admission_rejected"), req.URL.Path)
		Expect(rec.Header().Get("Retry-After")).To(Equal("7"), req.URL.Path)
	}

	DescribeTable("JSON routes",
		func(path, body string) {
			expectRejected(jsonRequest(path, body))
		},
		Entry("chat", "/v1/chat/completions", `{"model":"busy-model","messages":[{"role":"user","content":"hi"}]}`),
		Entry("completions", "/v1/completions", `{"model":"busy-model","prompt":"hi"}`),
		Entry("completions alias", "/completions", `{"model":"busy-model","prompt":"hi"}`),
		Entry("edits", "/v1/edits", `{"model":"busy-model","input":"hi","instruction":"fix"}`),
		Entry("embeddings", "/v1/embeddings", `{"model":"busy-model","input":"hi"}`),
		Entry("embeddings alias", "/embeddings", `{"model":"busy-model","input":"hi"}`),
		Entry("moderations", "/v1/moderations", `{"model":"busy-model","input":"hi"}`),
		Entry("speech", "/v1/audio/speech", `{"model":"busy-model","input":"hi"}`),
		Entry("image generation", "/v1/images/generations", `{"model":"busy-model","prompt":"a cat"}`),
		Entry("responses", "/v1/responses", `{"model":"busy-model","input":"hi"}`),
		Entry("responses alias", "/responses", `{"model":"busy-model","input":"hi"}`),
	)

	DescribeTable("multipart routes",
		func(path, model, fileField string) {
			expectRejected(multipartRequest(path, model, fileField))
		},
		Entry("transcriptions", "/v1/audio/transcriptions", modelName, "file"),
		Entry("diarization", "/v1/audio/diarization", modelName, "file"),
		Entry("sound classification", "/v1/audio/classification", modelName, "file"),
		Entry("inpainting", "/v1/images/inpainting", modelName, "image"),
		Entry("upscale", "/v1/images/upscale", upscalerName, "image"),
	)

	It("does not refuse a model without a limit while another model is saturated", func() {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, jsonRequest("/v1/embeddings", `{"model":"free-model","input":"hi"}`))
		Expect(rec.Code).NotTo(Equal(http.StatusTooManyRequests), rec.Body.String())
	})
})
