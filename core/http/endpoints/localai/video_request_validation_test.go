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

var _ = Describe("VideoEndpoint request numbers", func() {
	call := func(input *schema.VideoRequest) error {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/video", nil)
		c := e.NewContext(req, httptest.NewRecorder())
		input.Model = "m"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		// A valid request goes on to load the model, which a nil loader
		// cannot do, so only invalid requests are driven through the handler.
		return VideoEndpoint(nil, nil, config.NewApplicationConfig())(c)
	}

	DescribeTable("rejects a negative value with 400 before loading the model",
		func(input *schema.VideoRequest, field string) {
			err := call(input)
			Expect(err).To(HaveOccurred())
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), "got %v", err)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
			Expect(httpErr.Message).To(Equal("invalid value for '" + field + "'"))
		},
		Entry("width", &schema.VideoRequest{Width: -512}, "width"),
		Entry("height", &schema.VideoRequest{Height: -1}, "height"),
		Entry("num_frames", &schema.VideoRequest{NumFrames: -24}, "num_frames"),
		Entry("fps", &schema.VideoRequest{FPS: -1}, "fps"),
		Entry("step", &schema.VideoRequest{Step: -5}, "step"),
	)

	It("leaves unset (zero) and positive values to the backend", func() {
		for _, input := range []*schema.VideoRequest{
			{},
			{Width: 832, Height: 480, NumFrames: 49, FPS: 16, Step: 30},
		} {
			Expect(validateVideoRequestNumbers(input)).To(Succeed())
		}
	})
})
