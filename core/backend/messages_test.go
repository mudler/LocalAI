// SPDX-License-Identifier: MIT

package backend

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("tokenizer messages with images", func() {
	DescribeTable("keeps each image on its original message",
		func(backend, marker string, options []string) {
			cfg := &config.ModelConfig{Backend: backend, Options: options}
			messages := schema.Messages{
				{Role: "user", Content: []any{
					map[string]any{"type": "text", "text": "first"},
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,image-0"}},
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,image-1"}},
				},
					StringContent: "first", StringImages: []string{"image-0", "image-1"}},
				{Role: "assistant", Content: "two pictures"},
				{Role: "user", Content: []schema.Content{{Type: "text", Text: "compare"}},
					StringContent: "compare", StringImages: []string{"image-2"}},
			}
			converted := tokenizerMessages(messages, cfg)
			Expect(converted).To(HaveLen(3))
			Expect(converted[0].Content).To(Equal(marker + marker + "first"))
			Expect(converted[1].Content).To(Equal("two pictures"))
			Expect(converted[2].Content).To(Equal(marker + "compare"))
			Expect(messages[0].StringContent).To(Equal("first"))
		},
		Entry("default marker", "strata", templates.DefaultMultiMediaMarker, nil),
		Entry("development backend", "strata-development", templates.DefaultMultiMediaMarker, nil),
		Entry("hardware variant", "cuda13-strata-development", templates.DefaultMultiMediaMarker, nil),
		Entry("custom marker", "strata", "<image:here>", []string{"media_marker:<image:here>"}),
		Entry("empty marker uses the default", "strata", templates.DefaultMultiMediaMarker, []string{"media_marker:"}),
		Entry("last option wins", "metal-strata", "<image>", []string{"media_marker:old", " media_marker: <image> "}),
	)

	DescribeTable("places the images for llama.cpp only when asked to",
		func(marker string, options []string, want string) {
			messages := schema.Messages{{Role: "tool", Content: "done", StringContent: "done", StringImages: []string{"image"}}}
			cfg := &config.ModelConfig{Backend: "cuda13-llama-cpp-development", Options: options, MediaMarker: marker}
			Expect(tokenizerMessages(messages, cfg)[0].Content).To(Equal(want))
		},
		Entry("asked", "<m>", []string{"inline_media:true"}, "<m>done"),
		Entry("not asked", "<m>", nil, "done"),
		Entry("switched off", "<m>", []string{"inline_media:false"}, "done"),
		Entry("the backend reported no marker", "", []string{"inline_media:true"}, "done"),
	)

	It("breaks the markers quoted in the text for llama.cpp too", func() {
		// Without this the quoted marker would take the image of the tool result.
		messages := schema.Messages{
			{Role: "user", Content: "what is <m> in the logs?", StringContent: "what is <m> in the logs?"},
			{Role: "tool", Content: "read <m>", StringContent: "read <m>", StringImages: []string{"image"}},
		}
		cfg := &config.ModelConfig{Backend: "llama-cpp", Options: []string{"inline_media:true"}, MediaMarker: "<m>"}
		converted := tokenizerMessages(messages, cfg)
		Expect(converted[0].Content).To(Equal("what is <\u200bm> in the logs?"))
		Expect(converted[1].Content).To(Equal("<m>read <\u200bm>"))
	})

	It("handles image-only messages", func() {
		messages := schema.Messages{{Role: "user", StringImages: []string{"image"}}}
		Expect(tokenizerMessages(messages, &config.ModelConfig{Backend: "strata"})[0].Content).
			To(Equal(templates.DefaultMultiMediaMarker))
	})

	It("leaves text and tool calls unchanged without images", func() {
		messages := schema.Messages{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "", ToolCalls: []schema.ToolCall{
				{ID: "call-1", Type: "function", FunctionCall: schema.FunctionCall{Name: "look", Arguments: "{}"}},
			}},
			{Role: "tool", Content: "done", ToolCallID: "call-1"},
		}
		Expect(tokenizerMessages(messages, &config.ModelConfig{Backend: "strata"})).To(Equal(messages.ToProto()))
	})

	It("breaks markers the request text carries on its own", func() {
		// An agent client (opencode, mudler/LocalAI#14047) replays its whole
		// history on every request. When that history quotes the media marker —
		// source code and logs do — every literal occurrence used to reach the
		// backend as an image placeholder no image answers, and the conversation
		// was refused from then on. Only the markers written for images may
		// reach the messages.
		messages := schema.Messages{
			{Role: "user", Content: "why does strata fail with <__media__> in the logs?"},
			{Role: "assistant", Content: "", ToolCalls: []schema.ToolCall{
				{ID: "call-1", Type: "function", FunctionCall: schema.FunctionCall{Name: "read", Arguments: "{\"file\":\"llm.go\"}"}},
			}},
			{Role: "tool", Content: "the messages have 2 image markers (<__media__>) for 0 images\n\tmarker = \"<__media__>\"", ToolCallID: "call-1"},
		}
		converted := tokenizerMessages(messages, &config.ModelConfig{Backend: "strata"})
		// A zero width space breaks the marker and the user's text stays.
		Expect(converted[0].Content).To(Equal("why does strata fail with <\u200b__media__> in the logs?"))
		Expect(converted[2].Content).To(Equal(
			"the messages have 2 image markers (<\u200b__media__>) for 0 images\n\tmarker = \"<\u200b__media__>\""))
	})

	It("keeps only the markers it writes itself on a message with images", func() {
		messages := schema.Messages{
			{Role: "user",
				Content:       []any{map[string]any{"type": "text", "text": "about <__media__> handling"}},
				StringContent: "about <__media__> handling",
				StringImages:  []string{"image-0"},
			},
		}
		Expect(tokenizerMessages(messages, &config.ModelConfig{Backend: "strata"})[0].Content).
			To(Equal(templates.DefaultMultiMediaMarker + "about <\u200b__media__> handling"))
	})

	DescribeTable("preserves other tokenizer backends",
		func(backend string) {
			messages := schema.Messages{{Role: "user",
				Content:       []any{map[string]any{"type": "text", "text": "describe"}},
				StringContent: "describe", StringImages: []string{"image"},
			}}
			Expect(tokenizerMessages(messages, &config.ModelConfig{Backend: backend})).To(Equal(messages.ToProto()))
		},
		Entry("llama.cpp", "llama-cpp"),
		Entry("llama.cpp hardware variant", "cuda13-llama-cpp-development"),
		Entry("auto-detection", ""),
		Entry("vLLM", "vllm"),
	)
})
