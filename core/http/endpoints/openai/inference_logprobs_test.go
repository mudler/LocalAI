package openai

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	model "github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// logprobs=true asks for the logprob of every sampled token; top_logprobs
// (default 0) only adds that many alternatives per position. The backends
// read the Logprobs option as a candidate count and treat 0 as "off", so a
// request with top_logprobs 0 used to come back without any logprobs.
var _ = Describe("ComputeChoices logprobs options", func() {
	var (
		origInference modelInferenceFunc
		gotLogprobs   *int
		gotTop        *int
	)

	BeforeEach(func() {
		origInference = backend.ModelInferenceFunc
		gotLogprobs, gotTop = nil, nil
		backend.ModelInferenceFunc = func(
			ctx context.Context, s string, messages schema.Messages,
			images, videos, audios []string,
			loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader,
			o *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool,
			tools, toolChoice string,
			logprobs, topLogprobs *int,
			logitBias map[string]float64,
			metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			gotLogprobs, gotTop = logprobs, topLogprobs
			return func() (backend.LLMResponse, error) {
				return backend.LLMResponse{Response: "answer"}, nil
			}, nil
		}
	})

	AfterEach(func() {
		backend.ModelInferenceFunc = origInference
	})

	compute := func(enabled bool, top *int) {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		req := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{
				Logprobs:    schema.LogprobsValue{Enabled: enabled},
				TopLogprobs: top,
			},
			Context: ctx,
			Cancel:  cancel,
		}
		_, _, _, err := ComputeChoices(req, "prompt", &config.ModelConfig{}, nil, config.NewApplicationConfig(), nil,
			func(s string, c *[]schema.Choice) { *c = append(*c, schema.Choice{Text: s}) }, nil)
		Expect(err).ToNot(HaveOccurred())
	}

	It("keeps logprobs on when top_logprobs is 0", func() {
		zero := 0
		compute(true, &zero)
		Expect(gotLogprobs).ToNot(BeNil())
		Expect(*gotLogprobs).To(BeNumerically(">", 0))
		Expect(gotTop).ToNot(BeNil())
		Expect(*gotTop).To(Equal(0))
	})

	It("keeps logprobs on when top_logprobs is absent", func() {
		compute(true, nil)
		Expect(gotLogprobs).ToNot(BeNil())
		Expect(*gotLogprobs).To(BeNumerically(">", 0))
	})

	It("passes a positive top_logprobs through", func() {
		three := 3
		compute(true, &three)
		Expect(gotLogprobs).ToNot(BeNil())
		Expect(*gotLogprobs).To(Equal(3))
		Expect(gotTop).ToNot(BeNil())
		Expect(*gotTop).To(Equal(3))
	})

	It("sends nothing when logprobs is off", func() {
		five := 5
		compute(false, &five)
		Expect(gotLogprobs).To(BeNil())
		Expect(gotTop).To(BeNil())
	})
})
