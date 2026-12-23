package nibharness

import (
	"context"
	"slices"
	"strings"

	"github.com/mudler/cogito"
	"github.com/mudler/xlog"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// sink asks the trace for the sink of a request that starts now.
func (l hostPromptLLM) sink() (sink func(session.TraceStep)) {
	if l.trace == nil {
		return nil
	}
	defer recoverTrace()
	return l.trace()
}

// recoverTrace logs a panic of the trace: a record must not fail the model
// call. It is deferred.
func recoverTrace() {
	if r := recover(); r != nil {
		xlog.Error("nib: the model trace panicked", "panic", r)
	}
}

// report tells the trace what a request sent and, when the model answered,
// what it got back. cut says that the reply failed or did not end.
func report(sink func(session.TraceStep), req openai.ChatCompletionRequest, cut bool, reply ...openai.ChatCompletionMessage) {
	defer recoverTrace()
	step := session.TraceStep{Tools: req.Tools, Messages: append(slices.Clip(req.Messages), reply...)}
	// The tool loop also asks again after a reply with no text and no call.
	step.Incomplete = len(reply) > 0 && (cut || reply[0].Content == "" && len(reply[0].ToolCalls) == 0)
	sink(step)
}

// traceStream forwards events and reports the request once, with the reply
// that the events held.
func traceStream(ctx context.Context, sink func(session.TraceStep), req openai.ChatCompletionRequest, events <-chan cogito.StreamEvent) <-chan cogito.StreamEvent {
	out := make(chan cogito.StreamEvent, cap(events))
	go func() {
		var reply streamedReply
		reported, cut := false, true
		tell := func() {
			if !reported {
				reported = true
				report(sink, req, cut, reply.messages()...)
			}
		}
		// The consumer stops reading when ctx ends. The model's client can be
		// blocked sending to events, so they are read to the end.
		abandon := func() {
			tell()
			close(out)
			for range events {
			}
		}
		for {
			var ev cogito.StreamEvent
			var ok bool
			select {
			case ev, ok = <-events:
			case <-ctx.Done():
				abandon()
				return
			}
			if !ok {
				tell()
				close(out)
				return
			}
			if !reported {
				reply.add(ev)
				if ev.Type == cogito.StreamEventDone {
					cut = ev.FinishReason == string(openai.FinishReasonLength)
				}
				// Before the event is forwarded: the turn can end as soon as
				// the consumer sees it.
				if ev.Type == cogito.StreamEventDone || ev.Type == cogito.StreamEventError {
					tell()
				}
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				abandon()
				return
			}
		}
	}()
	return out
}

// streamedReply puts the deltas of a stream together.
type streamedReply struct {
	content, reasoning strings.Builder
	calls              []openai.ToolCall // in the order they first appeared
	at                 map[int]int       // ToolCallIndex to position in calls
}

func (r *streamedReply) add(ev cogito.StreamEvent) {
	switch ev.Type {
	case cogito.StreamEventContent:
		r.content.WriteString(ev.Content)
	case cogito.StreamEventReasoning:
		r.reasoning.WriteString(ev.Content)
	case cogito.StreamEventToolCall:
		i, ok := r.at[ev.ToolCallIndex]
		if !ok {
			if r.at == nil {
				r.at = map[int]int{}
			}
			i = len(r.calls)
			r.at[ev.ToolCallIndex] = i
			r.calls = append(r.calls, openai.ToolCall{Type: openai.ToolTypeFunction})
		}
		call := &r.calls[i]
		if ev.ToolCallID != "" {
			call.ID = ev.ToolCallID
		}
		if ev.ToolName != "" {
			call.Function.Name = ev.ToolName
		}
		call.Function.Arguments += ev.ToolArgs
	}
}

// messages is the reply as a message, or nothing when the stream held none.
func (r *streamedReply) messages() []openai.ChatCompletionMessage {
	if r.content.Len() == 0 && r.reasoning.Len() == 0 && len(r.calls) == 0 {
		return nil
	}
	return []openai.ChatCompletionMessage{{
		Role:             openai.ChatMessageRoleAssistant,
		Content:          r.content.String(),
		ReasoningContent: r.reasoning.String(),
		ToolCalls:        r.calls,
	}}
}
