package localai_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("VAD upload", func() {
	It("rejects a multipart body without a file", func() {
		body := "--xyz\r\nContent-Disposition: form-data; name=\"model\"\r\n\r\nm\r\n--xyz--\r\n"
		req := httptest.NewRequest(http.MethodPost, "/v1/vad", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, "multipart/form-data; boundary=xyz")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.VADRequest{
			BasicModelRequest: schema.BasicModelRequest{Model: "m"},
		})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})

		err := VADEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue())
		Expect(he.Code).To(Equal(http.StatusBadRequest))
	})

	It("rejects JSON without audio", func() {
		req := httptest.NewRequest(http.MethodPost, "/v1/vad", strings.NewReader(`{"model":"m","audio":[]}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.VADRequest{
			BasicModelRequest: schema.BasicModelRequest{Model: "m"},
		})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})

		err := VADEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue())
		Expect(he.Code).To(Equal(http.StatusBadRequest))
		Expect(he.Message).To(Equal("missing audio"))
	})

	It("rejects an empty multipart file", func() {
		body := "--xyz\r\nContent-Disposition: form-data; name=\"file\"; filename=\"speech.wav\"\r\nContent-Type: application/octet-stream\r\n\r\n\r\n--xyz--\r\n"
		req := httptest.NewRequest(http.MethodPost, "/v1/vad", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, "multipart/form-data; boundary=xyz")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.VADRequest{
			BasicModelRequest: schema.BasicModelRequest{Model: "m"},
		})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})

		err := VADEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue())
		Expect(he.Code).To(Equal(http.StatusBadRequest))
		Expect(he.Message).To(Equal("empty file upload"))
	})
})
