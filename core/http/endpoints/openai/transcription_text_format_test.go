package openai

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// OpenAI names the plain-text transcription format "text", and so do the
// docs; "txt" is the older LocalAI name.
var _ = Describe("transcription response_format text", func() {
	run := func(format string) error {
		// No file part: the request gets past the response_format check and
		// stops at the upload, before any backend is needed.
		body := "--xyz\r\nContent-Disposition: form-data; name=\"response_format\"\r\n\r\n" + format + "\r\n--xyz--\r\n"
		req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader(body))
		req.Header.Set("Content-Type", "multipart/form-data; boundary=xyz")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.OpenAIRequest{PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: "m"}}})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		return TranscriptEndpoint(nil, nil, config.NewApplicationConfig())(c)
	}

	for _, format := range []string{"text", "txt"} {
		It("accepts response_format="+format, func() {
			err := run(format)
			var he *echo.HTTPError
			Expect(errors.As(err, &he)).To(BeTrue(), "expected *echo.HTTPError, got %T: %v", err, err)
			Expect(fmt.Sprint(he.Message)).NotTo(ContainSubstring("response_format"))
			Expect(fmt.Sprint(he.Message)).To(ContainSubstring(`"file"`))
		})
	}
})
