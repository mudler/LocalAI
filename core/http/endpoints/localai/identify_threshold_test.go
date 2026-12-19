package localai

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("identify endpoints threshold", func() {
	call := func(handler echo.HandlerFunc, input any) error {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		c := e.NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		// A valid request goes on to decode its input and load the model,
		// which nil dependencies cannot do, so only rejected requests are
		// driven through the handlers.
		return handler(c)
	}

	expectBadThreshold := func(err error) {
		Expect(err).To(HaveOccurred())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue(), "got %v", err)
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(httpErr.Message).To(ContainSubstring("invalid value for 'threshold'"))
	}

	It("rejects a negative threshold on /v1/face/identify", func() {
		input := &schema.FaceIdentifyRequest{Threshold: -0.35}
		input.Model = "m"
		expectBadThreshold(call(FaceIdentifyEndpoint(nil, nil, config.NewApplicationConfig(), nil), input))
	})

	It("rejects a negative threshold on /v1/voice/identify", func() {
		input := &schema.VoiceIdentifyRequest{Threshold: -0.25}
		input.Model = "m"
		expectBadThreshold(call(VoiceIdentifyEndpoint(nil, nil, config.NewApplicationConfig(), nil), input))
	})

	It("accepts an unset, zero or positive threshold", func() {
		for _, threshold := range []float32{0, 0.25, 1, 2} {
			Expect(validateIdentifyThreshold(threshold)).To(Succeed())
		}
	})
})
