// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const preambleText = "Let me look that up."

// installPreambleBackend stubs inference like trailBackend, but the round
// that calls the MCP tool first says a short sentence, the way many models
// announce a tool call.
func installPreambleBackend() {
	original := backend.ModelInferenceFunc
	DeferCleanup(func() { backend.ModelInferenceFunc = original })
	backend.ModelInferenceFunc = func(
		ctx context.Context, prompt string, messages schema.Messages,
		images, videos, audios []string, loader *model.ModelLoader,
		cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
		tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
		logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
	) (func() (backend.LLMResponse, error), error) {
		wantTool := tools != "" && (len(messages) == 0 || messages[len(messages)-1].Role != "tool")
		return func() (backend.LLMResponse, error) {
			usage := backend.TokenUsage{Prompt: 5, Completion: 7}
			text := trailAnswer
			var deltas []*pb.ChatDelta
			if wantTool {
				text = preambleText
				deltas = []*pb.ChatDelta{{
					Content:   preambleText,
					ToolCalls: []*pb.ToolCallDelta{{Index: 0, Id: "call_1", Name: trailToolName, Arguments: `{"account":"main"}`}},
				}}
			}
			if tokenCallback != nil {
				tokenCallback(text, backend.TokenUsage{})
			}
			return backend.LLMResponse{Response: text, ChatDeltas: deltas, Usage: usage}, nil
		}, nil
	}
}

func expectPreambleTrail(output []schema.ORItemField) {
	Expect(itemTypes(output)).To(Equal([]string{"message", "function_call", "function_call_output", "message"}))
	Expect(outputText(output[0])).To(Equal(preambleText))
	expectToolPair(output[1], output[2])
	Expect(outputText(output[3])).To(Equal(trailAnswer))
}

var _ = Describe("Responses keep the text said before a server-side MCP tool call", func() {
	var (
		toolCalls atomic.Int32
		cfg       *config.ModelConfig
		evaluator *templates.Evaluator
	)

	BeforeEach(func() {
		installPreambleBackend()
		toolCalls.Store(0)
		cfg = &config.ModelConfig{Name: "test-model"}
		evaluator = templates.NewEvaluator("")
	})

	It("keeps it on the non-streaming path", func() {
		exec := newTrailExecutor(&toolCalls)
		c, recorder := trailContext()
		input, openAIReq := trailRequest(c.Request().Context(), exec, false)
		responseID := "resp_preamble_nonstream"
		DeferCleanup(func() { GetGlobalStore().Delete(responseID) })

		Expect(handleOpenResponsesNonStream(c, responseID, 1, input, cfg, nil, nil, config.NewApplicationConfig(), "", openAIReq, nil, true, true, exec, evaluator, 0, nil)).To(Succeed())
		Expect(toolCalls.Load()).To(Equal(int32(1)))

		var resp schema.ORResponseResource
		Expect(json.Unmarshal(recorder.Body.Bytes(), &resp)).To(Succeed())
		expectPreambleTrail(resp.Output)
	})

	It("closes the streamed message and keeps it in the completed response", func() {
		exec := newTrailExecutor(&toolCalls)
		c, recorder := trailContext()
		input, openAIReq := trailRequest(c.Request().Context(), exec, true)
		responseID := "resp_preamble_stream"
		DeferCleanup(func() { GetGlobalStore().Delete(responseID) })

		Expect(handleOpenResponsesStream(c, responseID, 1, input, cfg, nil, nil, config.NewApplicationConfig(), "", openAIReq, nil, true, true, exec, evaluator)).To(Succeed())
		Expect(toolCalls.Load()).To(Equal(int32(1)))

		// Every item the stream opens is also finished.
		added := map[string]bool{}
		done := map[string]bool{}
		for _, line := range strings.Split(recorder.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
				continue
			}
			var event schema.ORStreamEvent
			Expect(json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event)).To(Succeed())
			if event.Item == nil {
				continue
			}
			switch event.Type {
			case "response.output_item.added":
				added[event.Item.ID] = true
			case "response.output_item.done":
				done[event.Item.ID] = true
			}
		}
		Expect(done).To(Equal(added))

		completed := completedFromSSE(recorder.Body.String())
		Expect(completed).NotTo(BeNil())
		expectPreambleTrail(completed.Output)
	})
})
