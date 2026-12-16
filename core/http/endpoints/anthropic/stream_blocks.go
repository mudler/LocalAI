package anthropic

import (
	"github.com/mudler/LocalAI/core/schema"
)

// blockStream writes the content blocks of a streamed assistant turn. One
// block is open at a time: starting one of another type closes it first, so
// the blocks come out whole, numbered, and in the order the model wrote them.
type blockStream struct {
	send  func(schema.AnthropicStreamEvent)
	index int
	// open is the type of the block at index, empty when it has not started.
	open string
}

func (b *blockStream) start(block schema.AnthropicContentBlock) {
	b.close()
	b.open = block.Type
	b.send(schema.AnthropicStreamEvent{
		Type:         "content_block_start",
		Index:        intPtr(b.index),
		ContentBlock: &block,
	})
}

func (b *blockStream) delta(delta schema.AnthropicStreamDelta) {
	b.send(schema.AnthropicStreamEvent{
		Type:  "content_block_delta",
		Index: intPtr(b.index),
		Delta: &delta,
	})
}

// openText starts a text block, unless one is open.
func (b *blockStream) openText() {
	if b.open != "text" {
		b.start(schema.AnthropicContentBlock{Type: "text"})
	}
}

func (b *blockStream) text(text string) {
	if text == "" {
		return
	}
	b.openText()
	b.delta(schema.AnthropicStreamDelta{Type: "text_delta", Text: text})
}

func (b *blockStream) thinking(reasoning string) {
	if reasoning == "" {
		return
	}
	if b.open != "thinking" {
		b.start(schema.AnthropicContentBlock{Type: "thinking"})
	}
	b.delta(schema.AnthropicStreamDelta{Type: "thinking_delta", Thinking: reasoning})
}

// toolUse writes a whole tool_use block.
func (b *blockStream) toolUse(id, name, arguments string) {
	b.start(schema.AnthropicContentBlock{Type: "tool_use", ID: id, Name: name})
	b.delta(schema.AnthropicStreamDelta{Type: "input_json_delta", PartialJSON: anthropicInputJSON(arguments)})
	b.close()
}

// close ends the open block, if any.
func (b *blockStream) close() {
	if b.open == "" {
		return
	}
	if b.open == "thinking" {
		b.delta(schema.AnthropicStreamDelta{Type: "signature_delta", Signature: syntheticThinkingSignature()})
	}
	b.send(schema.AnthropicStreamEvent{
		Type:  "content_block_stop",
		Index: intPtr(b.index),
	})
	b.open = ""
	b.index++
}

// empty tells whether no block has started.
func (b *blockStream) empty() bool {
	return b.index == 0 && b.open == ""
}
