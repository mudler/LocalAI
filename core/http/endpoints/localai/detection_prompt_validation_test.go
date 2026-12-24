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

var _ = Describe("DetectionEndpoint prompt shapes", func() {
	call := func(input *schema.DetectionRequest) error {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/detection", nil)
		c := e.NewContext(req, httptest.NewRecorder())
		input.Model = "m"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		// A valid request goes on to load the model, which a nil loader
		// cannot do, so only invalid requests are driven through the handler.
		return DetectionEndpoint(nil, nil, config.NewApplicationConfig())(c)
	}

	DescribeTable("rejects a partial point or box with 400 before loading the model",
		func(input *schema.DetectionRequest, field string) {
			err := call(input)
			Expect(err).To(HaveOccurred())
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), "got %v", err)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
			Expect(httpErr.Message).To(ContainSubstring("invalid value for '" + field + "'"))
		},
		Entry("a point without its label", &schema.DetectionRequest{Points: []float32{10, 20}}, "points"),
		Entry("a second point cut short", &schema.DetectionRequest{Points: []float32{10, 20, 1, 30}}, "points"),
		Entry("a box with three numbers", &schema.DetectionRequest{Boxes: []float32{0, 0, 50}}, "boxes"),
		Entry("a second box cut short", &schema.DetectionRequest{Boxes: []float32{0, 0, 50, 50, 10, 10}}, "boxes"),
	)

	It("accepts whole triples and quads, and no prompts at all", func() {
		for _, input := range []*schema.DetectionRequest{
			{},
			{Points: []float32{10, 20, 1, 30, 40, 0}},
			{Boxes: []float32{0, 0, 50, 50}},
			{Prompt: "cat"},
		} {
			Expect(validateDetectionPrompts(input)).To(Succeed())
		}
	})
})
