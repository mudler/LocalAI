package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Anthropic's thinking parameter takes "enabled" (with a budget), "adaptive"
// (the model decides how much to think) and "disabled". Both "enabled" and
// "adaptive" ask for thinking blocks in the reply.
var _ = Describe("Anthropic thinking types", func() {
	origInference := backend.ModelInferenceFunc
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	BeforeEach(func() {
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
			deltas := []*proto.ChatDelta{{ReasoningContent: "Rome is in Italy."}, {Content: "Sunny."}}
			return func() (backend.LLMResponse, error) {
				if tokenCallback != nil {
					for _, d := range deltas {
						tokenCallback(d.Content, backend.TokenUsage{ChatDeltas: []*proto.ChatDelta{d}})
					}
				}
				return backend.LLMResponse{Response: "Sunny.", ChatDeltas: deltas}, nil
			}, nil
		}
	})

	run := func(thinkingType string, stream bool) string {
		input := &schema.AnthropicRequest{Model: "test-model", MaxTokens: 100, Stream: stream,
			Thinking: &schema.AnthropicThinkingParam{Type: thinkingType}}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		openAIReq := &schema.OpenAIRequest{Context: ctx, Cancel: cancel}
		openAIReq.Model = input.Model
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/messages", nil), rec)
		evaluator := templates.NewEvaluator(GinkgoT().TempDir())
		var err error
		if stream {
			err = handleAnthropicStream(c, "id1", input, &config.ModelConfig{}, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, nil, false, nil, evaluator)
		} else {
			err = handleAnthropicNonStream(c, "id1", input, &config.ModelConfig{}, nil, nil, config.NewApplicationConfig(), "prompt", openAIReq, nil, false, nil, evaluator)
		}
		Expect(err).ToNot(HaveOccurred())
		return rec.Body.String()
	}

	nonStreamBlocks := func(body string) []schema.AnthropicContentBlock {
		var resp schema.AnthropicResponse
		Expect(json.Unmarshal([]byte(body), &resp)).To(Succeed())
		return resp.Content
	}

	DescribeTable("non-streaming reply",
		func(thinkingType string, wantThinking bool) {
			blocks := nonStreamBlocks(run(thinkingType, false))
			Expect(blocks).NotTo(BeEmpty())
			if wantThinking {
				Expect(blocks[0].Type).To(Equal("thinking"))
				Expect(blocks[0].Thinking).To(Equal("Rome is in Italy."))
			} else {
				for _, b := range blocks {
					Expect(b.Type).NotTo(Equal("thinking"))
				}
			}
		},
		Entry("enabled", "enabled", true),
		Entry("adaptive", "adaptive", true),
		Entry("disabled", "disabled", false),
	)

	DescribeTable("streaming reply",
		func(thinkingType string, wantThinking bool) {
			var thinking string
			for _, e := range mcpStreamEvents(run(thinkingType, true)) {
				if e.Type == "content_block_delta" && e.Delta != nil {
					thinking += e.Delta.Thinking
				}
			}
			if wantThinking {
				Expect(thinking).To(Equal("Rome is in Italy."))
			} else {
				Expect(thinking).To(BeEmpty())
			}
		},
		Entry("enabled", "enabled", true),
		Entry("adaptive", "adaptive", true),
		Entry("disabled", "disabled", false),
	)
})
