package nibharness

import (
	"context"
	"errors"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// scriptedLLM returns what the spec set, whatever it is asked.
type scriptedLLM struct {
	cogito.LLM
	reply  cogito.LLMReply
	events chan cogito.StreamEvent
	err    error
}

func (s scriptedLLM) CreateChatCompletion(context.Context, openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	return s.reply, cogito.LLMUsage{}, s.err
}

func (s scriptedLLM) CreateChatCompletionStream(context.Context, openai.ChatCompletionRequest) (<-chan cogito.StreamEvent, error) {
	return s.events, s.err
}

func queued(events ...cogito.StreamEvent) chan cogito.StreamEvent {
	ch := make(chan cogito.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)
	return ch
}

var _ = Describe("the trace of one request", func() {
	var steps chan session.TraceStep
	var trace func(session.TraceStep)
	begin := func() func(session.TraceStep) { return trace }
	req := openai.ChatCompletionRequest{Messages: []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}}

	BeforeEach(func() {
		// The sink keeps its own channel: a stream goroutine of an earlier spec
		// can report late, and must not report into this one.
		own := make(chan session.TraceStep, 8)
		steps = own
		trace = func(s session.TraceStep) { own <- s }
	})

	stream := func(ctx context.Context, llm scriptedLLM) (<-chan cogito.StreamEvent, error) {
		return forHost(llm, nil, begin, nil).(cogito.StreamingLLM).CreateChatCompletionStream(ctx, req)
	}
	// reportedStep returns the one step of the request.
	reportedStep := func() session.TraceStep {
		var step session.TraceStep
		Eventually(steps).Should(Receive(&step))
		Consistently(steps, "50ms").ShouldNot(Receive())
		return step
	}
	reported := func() []openai.ChatCompletionMessage { return reportedStep().Messages }

	It("puts the deltas of two calls together", func() {
		out, err := stream(context.Background(), scriptedLLM{events: queued(
			cogito.StreamEvent{Type: cogito.StreamEventToolCall, ToolCallIndex: 0, ToolCallID: "a", ToolName: "read", ToolArgs: `{"p":`},
			cogito.StreamEvent{Type: cogito.StreamEventToolCall, ToolCallIndex: 1, ToolCallID: "b", ToolName: "find"},
			cogito.StreamEvent{Type: cogito.StreamEventToolCall, ToolCallIndex: 0, ToolArgs: `1}`},
			cogito.StreamEvent{Type: cogito.StreamEventToolCall, ToolCallIndex: 1, ToolArgs: `{"q":2}`},
			cogito.StreamEvent{Type: cogito.StreamEventDone, FinishReason: "tool_calls"},
		)})
		Expect(err).ToNot(HaveOccurred())
		for range out {
		}
		step := reportedStep()
		Expect(step.Incomplete).To(BeFalse())
		Expect(step.Messages[1].ToolCalls).To(Equal([]openai.ToolCall{
			{ID: "a", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: `{"p":1}`}},
			{ID: "b", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "find", Arguments: `{"q":2}`}},
		}))
	})

	DescribeTable("marks a streamed reply that the loop may ask for again",
		func(want bool, events ...cogito.StreamEvent) {
			out, err := stream(context.Background(), scriptedLLM{events: queued(events...)})
			Expect(err).ToNot(HaveOccurred())
			for range out {
			}
			Expect(reportedStep().Incomplete).To(Equal(want))
		},
		Entry("done", false, cogito.StreamEvent{Type: cogito.StreamEventContent, Content: "x"}, cogito.StreamEvent{Type: cogito.StreamEventDone, FinishReason: "stop"}),
		Entry("failed", true, cogito.StreamEvent{Type: cogito.StreamEventContent, Content: "x"}, cogito.StreamEvent{Type: cogito.StreamEventError}),
		Entry("closed early", true, cogito.StreamEvent{Type: cogito.StreamEventContent, Content: "x"}),
		Entry("cut at the output limit", true, cogito.StreamEvent{Type: cogito.StreamEventContent, Content: "x"}, cogito.StreamEvent{Type: cogito.StreamEventDone, FinishReason: "length"}),
		Entry("reasoning only", true, cogito.StreamEvent{Type: cogito.StreamEventReasoning, Content: "x"}, cogito.StreamEvent{Type: cogito.StreamEventDone, FinishReason: "stop"}),
		Entry("failed with no reply", false, cogito.StreamEvent{Type: cogito.StreamEventError}),
	)

	DescribeTable("marks a reply that the loop may ask for again",
		func(want bool, finish openai.FinishReason, content string) {
			llm := scriptedLLM{reply: cogito.LLMReply{ChatCompletionResponse: openai.ChatCompletionResponse{
				Choices: []openai.ChatCompletionChoice{{FinishReason: finish, Message: openai.ChatCompletionMessage{Role: "assistant", Content: content}}},
			}}}
			_, _, err := forHost(llm, nil, begin, nil).CreateChatCompletion(context.Background(), req)
			Expect(err).ToNot(HaveOccurred())
			Expect(reportedStep().Incomplete).To(Equal(want))
		},
		Entry("answered", false, openai.FinishReasonStop, "x"),
		Entry("cut at the output limit", true, openai.FinishReasonLength, "x"),
		Entry("empty", true, openai.FinishReasonStop, ""),
	)

	It("leaves a request with no sink as it is", func() {
		events := queued(cogito.StreamEvent{Type: cogito.StreamEventDone})
		trace = nil
		out, err := stream(context.Background(), scriptedLLM{events: events})
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(BeIdenticalTo((<-chan cogito.StreamEvent)(events)), "the stream is not wrapped")
	})

	It("asks for the sink when the request starts", func() {
		asked := 0
		_, err := forHost(scriptedLLM{events: queued()}, nil, func() func(session.TraceStep) {
			asked++
			return trace
		}, nil).(cogito.StreamingLLM).CreateChatCompletionStream(context.Background(), req)
		Expect(err).ToNot(HaveOccurred())
		Expect(asked).To(Equal(1), "before any event is read")
	})

	It("survives a trace that panics", func() {
		events := []cogito.StreamEvent{{Type: cogito.StreamEventContent, Content: "x"}, {Type: cogito.StreamEventDone}}
		trace = func(session.TraceStep) { panic("broken recorder") }
		out, err := stream(context.Background(), scriptedLLM{events: queued(events...)})
		Expect(err).ToNot(HaveOccurred())
		var got []cogito.StreamEvent
		for e := range out {
			got = append(got, e)
		}
		Expect(got).To(Equal(events))
		_, _, err = forHost(scriptedLLM{}, nil, begin, nil).CreateChatCompletion(context.Background(), req)
		Expect(err).ToNot(HaveOccurred())
	})

	It("holds the reply and its reasoning", func() {
		llm := scriptedLLM{reply: cogito.LLMReply{ReasoningContent: "why", ChatCompletionResponse: openai.ChatCompletionResponse{
			Choices: []openai.ChatCompletionChoice{{Message: openai.ChatCompletionMessage{Role: "assistant", Content: "yes"}}},
		}}}
		_, _, err := forHost(llm, nil, begin, nil).CreateChatCompletion(context.Background(), req)
		Expect(err).ToNot(HaveOccurred())
		Expect(reported()).To(Equal(append(req.Messages[:1:1],
			openai.ChatCompletionMessage{Role: "assistant", Content: "yes", ReasoningContent: "why"})))
	})

	It("holds the request only when the request fails", func() {
		boom := errors.New("boom")
		_, _, err := forHost(scriptedLLM{err: boom}, nil, begin, nil).CreateChatCompletion(context.Background(), req)
		Expect(err).To(MatchError(boom))
		Expect(reported()).To(Equal(req.Messages))
	})

	It("holds the request only when the stream does not open", func() {
		boom := errors.New("boom")
		_, err := stream(context.Background(), scriptedLLM{err: boom})
		Expect(err).To(MatchError(boom))
		Expect(reported()).To(Equal(req.Messages))
	})

	DescribeTable("reports a stream once and forwards it unchanged",
		func(events []cogito.StreamEvent) {
			out, err := stream(context.Background(), scriptedLLM{events: queued(events...)})
			Expect(err).ToNot(HaveOccurred())
			var got []cogito.StreamEvent
			for e := range out {
				got = append(got, e)
			}
			Expect(got).To(Equal(events))
			messages := reported()
			Expect(messages).To(HaveLen(2))
			Expect(messages[1].Content).To(Equal("par"))
		},
		Entry("ended by done", []cogito.StreamEvent{{Type: cogito.StreamEventContent, Content: "par"}, {Type: cogito.StreamEventDone}}),
		Entry("ended by an error", []cogito.StreamEvent{{Type: cogito.StreamEventContent, Content: "par"}, {Type: cogito.StreamEventError, Error: errors.New("cut")}}),
		Entry("closed with neither", []cogito.StreamEvent{{Type: cogito.StreamEventContent, Content: "par"}}),
		Entry("done, then an error", []cogito.StreamEvent{{Type: cogito.StreamEventContent, Content: "par"}, {Type: cogito.StreamEventDone}, {Type: cogito.StreamEventError}}),
	)

	It("has the step before the consumer sees done", func() {
		out, err := stream(context.Background(), scriptedLLM{events: queued(cogito.StreamEvent{Type: cogito.StreamEventDone})})
		Expect(err).ToNot(HaveOccurred())
		<-out
		Expect(steps).To(HaveLen(1))
	})

	It("reports and ends when cancelled while the model is silent", func() {
		ctx, cancel := context.WithCancel(context.Background())
		events := make(chan cogito.StreamEvent)
		DeferCleanup(func() { close(events) })
		out, err := stream(ctx, scriptedLLM{events: events})
		Expect(err).ToNot(HaveOccurred())
		cancel()
		Eventually(out).Should(BeClosed())
		Expect(reported()).To(Equal(req.Messages))
	})

	It("reports and lets the model finish when cancelled with nobody reading", func() {
		ctx, cancel := context.WithCancel(context.Background())
		events := make(chan cogito.StreamEvent)
		sent := make(chan struct{})
		go func() {
			defer close(sent)
			defer close(events)
			for range 100 {
				events <- cogito.StreamEvent{Type: cogito.StreamEventContent, Content: "x"}
			}
		}()
		_, err := stream(ctx, scriptedLLM{events: events})
		Expect(err).ToNot(HaveOccurred())
		cancel()
		Eventually(sent).Should(BeClosed())
		Expect(reported()).ToNot(BeEmpty())
	})

	It("leaves the stream alone when off", func() {
		events := queued()
		out, err := forHost(scriptedLLM{events: events}, nil, nil, nil).(cogito.StreamingLLM).CreateChatCompletionStream(context.Background(), req)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal((<-chan cogito.StreamEvent)(events)))
	})
})
