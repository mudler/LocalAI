package openai

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A function_call_output item of the Realtime conversation becomes a tool
// message linked to its call by tool_call_id and named after the function,
// as the chat templates expect (the same rule as #13736 for /v1/responses).
var _ = Describe("Realtime function_call_output in the model history", func() {
	It("links the tool result to its call and names the function", func() {
		m := &fakeModel{cfg: &config.ModelConfig{}, predictResp: backend.LLMResponse{Response: "It is 21 degrees."}}
		session := &Session{
			OutputSampleRate: 24000,
			ModelInterface:   m,
			ModelConfig:      &config.ModelConfig{},
			OutputModalities: []types.Modality{types.ModalityText},
		}
		conv := &Conversation{Items: []*types.MessageItemUnion{
			{User: &types.MessageItemUser{ID: "u1", Content: []types.MessageContentInput{{Type: types.MessageContentTypeInputText, Text: "Weather in Paris?"}}}},
			{FunctionCall: &types.MessageItemFunctionCall{ID: "f1", CallID: "call_1", Name: "get_weather", Arguments: `{"city":"Paris"}`}},
			{FunctionCallOutput: &types.MessageItemFunctionCallOutput{ID: "o1", CallID: "call_1", Output: `{"temperature_c":21}`}},
		}}

		triggerResponse(context.Background(), session, conv, &fakeTransport{}, nil)

		var tool *schema.Message
		for i := range m.lastMessages {
			if m.lastMessages[i].Role == "tool" {
				tool = &m.lastMessages[i]
			}
		}
		Expect(tool).NotTo(BeNil(), "messages: %+v", m.lastMessages)
		Expect(tool.ToolCallID).To(Equal("call_1"))
		Expect(tool.Name).To(Equal("get_weather"))
		Expect(tool.StringContent).To(Equal(`{"temperature_c":21}`))
	})
})
