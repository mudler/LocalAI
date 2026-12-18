//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

func chatOpts(msgs ...*pb.Message) *pb.PredictOptions {
	return &pb.PredictOptions{UseTokenizerTemplate: true, Messages: msgs, Temperature: 0.7, TopP: 0.9, Tokens: 64}
}

func user(s string) *pb.Message { return &pb.Message{Role: "user", Content: s} }

const weatherTool = `[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]`

// body builds the request body ds4 sends for o and decodes it.
func body(o *pb.PredictOptions) map[string]any {
	b, err := openAI.BuildRequest(o, modelID, false)
	Expect(err).ToNot(HaveOccurred())
	var got map[string]any
	Expect(json.Unmarshal(b, &got)).To(Succeed())
	return got
}

// loggedBodies reads the request bodies a stub logged.
func loggedBodies(log string) []map[string]any {
	b, _ := os.ReadFile(log)
	var out []map[string]any
	for _, l := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(l, "body "); ok {
			var m map[string]any
			Expect(json.Unmarshal([]byte(rest), &m)).To(Succeed())
			out = append(out, m)
		}
	}
	return out
}

var _ = Describe("ds4 request body", func() {
	It("sends the structured chat, tools, tool_choice and the sampling fields as the request carries them", func() {
		o := chatOpts(
			&pb.Message{Role: "system", Content: "Be brief."},
			user("Weather in Paris?"),
			&pb.Message{Role: "assistant", ToolCalls: `[{"id":"c0","type":"function","function":{"name":"get_weather","arguments":"{}"}}]`, ReasoningContent: "r"},
			&pb.Message{Role: "tool", ToolCallId: "c0", Content: "sunny"},
		)
		o.Tools, o.ToolChoice = weatherTool, "required"
		o.StopPrompts = []string{"<｜end▁of▁sentence｜>"}
		o.TopK, o.MinP, o.Seed = 0, 0, 42
		o.PresencePenalty, o.FrequencyPenalty, o.LogitBias, o.Logprobs = 1.5, 0.5, `{"42":5}`, 2
		got := body(o)

		Expect(got).To(HaveKeyWithValue("model", "ds4"))
		Expect(got).To(HaveKey("tools"))
		Expect(got).To(HaveKeyWithValue("tool_choice", "required"))
		Expect(got).To(HaveKeyWithValue("temperature", BeNumerically("~", 0.7, 1e-6)))
		Expect(got).To(HaveKeyWithValue("top_p", BeNumerically("~", 0.9, 1e-6)))
		Expect(got).To(HaveKeyWithValue("top_k", BeNumerically("==", 0)))
		Expect(got).To(HaveKeyWithValue("min_p", BeNumerically("==", 0)))
		Expect(got).To(HaveKeyWithValue("seed", BeNumerically("==", 42)))
		Expect(got).To(HaveKeyWithValue("max_tokens", BeNumerically("==", 64)))
		Expect(got).To(HaveKeyWithValue("stop", ConsistOf("<｜end▁of▁sentence｜>")))
		for _, k := range []string{"presence_penalty", "frequency_penalty", "logit_bias", "logprobs", "top_logprobs", "prompt", "enable_thinking", "think", "reasoning_effort"} {
			Expect(got).ToNot(HaveKey(k))
		}
		msgs := got["messages"].([]any)
		Expect(msgs).To(HaveLen(4))
		Expect(msgs[2]).To(HaveKey("tool_calls"))
		Expect(msgs[2]).To(HaveKeyWithValue("reasoning_content", "r"))
		Expect(msgs[3]).To(HaveKeyWithValue("tool_call_id", "c0"))
	})

	It("sends thinking as think, and reasoning_effort only for upstream's names while thinking is on", func() {
		think := func(md map[string]string) map[string]any {
			o := chatOpts(user("hi"))
			o.Metadata = md
			return body(o)
		}
		got := think(map[string]string{"enable_thinking": "true", "reasoning_effort": "max"})
		Expect(got).To(HaveKeyWithValue("think", true))
		Expect(got).To(HaveKeyWithValue("reasoning_effort", "max"))

		for _, effort := range []string{"xhigh", "high", "medium", "low", "minimal", "none"} {
			Expect(think(map[string]string{"reasoning_effort": effort})).To(HaveKeyWithValue("reasoning_effort", effort))
		}
		got = think(map[string]string{"reasoning_effort": "extreme"})
		Expect(got).ToNot(HaveKey("reasoning_effort"), "ds4-server answers 400 to a name it does not know")
		Expect(got).ToNot(HaveKey("think"), "thinking stays at the server's default")

		for _, off := range []string{"false", "0", "maybe"} {
			got = think(map[string]string{"enable_thinking": off, "reasoning_effort": "high"})
			Expect(got).To(HaveKeyWithValue("think", false), off)
			Expect(got).ToNot(HaveKey("reasoning_effort"), off)
		}
		Expect(think(map[string]string{"enable_thinking": "1"})).To(HaveKeyWithValue("think", true))
	})

	It("turns thinking off for a plain prompt unless the request asks for it", func() {
		plain := func(md map[string]string) map[string]any {
			return body(&pb.PredictOptions{Prompt: "The capital of France is", Metadata: md})
		}
		got := plain(nil)
		Expect(got).To(HaveKeyWithValue("think", false), "ds4-server renders a prompt as a chat, which thinks by default")
		Expect(got).ToNot(HaveKey("reasoning_effort"))
		got = plain(map[string]string{"reasoning_effort": "high"})
		Expect(got).To(HaveKeyWithValue("think", false))
		Expect(got).ToNot(HaveKey("reasoning_effort"))

		got = plain(map[string]string{"enable_thinking": "true", "reasoning_effort": "low"})
		Expect(got).To(HaveKeyWithValue("think", true))
		Expect(got).To(HaveKeyWithValue("reasoning_effort", "low"))
		got = plain(map[string]string{"enable_thinking": "1", "reasoning_effort": "extreme"})
		Expect(got).To(HaveKeyWithValue("think", true))
		Expect(got).ToNot(HaveKey("reasoning_effort"))
	})

	It("answers a grammar, media and tools without structured messages without them", func() {
		o := chatOpts(user("hi"))
		o.Grammar, o.Images = `root ::= "a"`, []string{"aGk="}
		Expect(openAI.CheckRequest(o)).To(Succeed())
		got := body(o)
		Expect(got).ToNot(HaveKey("grammar"))
		Expect(got).ToNot(HaveKey("images"))

		p := &pb.PredictOptions{Prompt: "The capital of France is", Tools: weatherTool, ToolChoice: "auto", Logprobs: 50}
		Expect(openAI.CheckRequest(p)).To(Succeed())
		got = body(p)
		Expect(got).To(HaveKeyWithValue("prompt", "The capital of France is"))
		Expect(got).ToNot(HaveKey("tools"))
		Expect(got).ToNot(HaveKey("tool_choice"))
		Expect(got).ToNot(HaveKey("messages"))
		Expect(got).ToNot(HaveKey("logprobs"))
	})
})

var _ = Describe("ds4-server at the pin", func() {
	It("still refuses a request with the errors of an incomplete route that the backend waits on", func() {
		dir := os.Getenv("DS4_SOURCE")
		if dir == "" {
			Skip("needs upstream's source; make test clones it and sets DS4_SOURCE")
		}
		src, err := os.ReadFile(filepath.Join(dir, "ds4_distributed.c"))
		Expect(err).ToNot(HaveOccurred())
		for _, format := range []string{"distributed route incomplete: missing layer %u", "coordinator route does not start at layer 0"} {
			Expect(string(src)).To(ContainSubstring(`"`+format+`"`), "a route error of dist_coordinator_build_route_plan changed; update routeIncomplete")
			msg := strings.Replace(format, "%u", "20", 1)
			Expect(routeIncomplete.MatchString("ds4: ds4-server answered 500: "+msg)).To(BeTrue(), msg)
			Expect(routeIncomplete.MatchString("ds4: ds4-server failed while streaming: "+msg)).To(BeTrue(), msg)
		}
	})
})

var _ = Describe("ds4 predictions against a stub ds4-server", func() {
	var (
		b   *DS4
		log string
	)
	BeforeEach(func() {
		b = NewDS4()
		log = filepath.Join(GinkgoT().TempDir(), "stub.log")
	})
	AfterEach(func() { _ = b.Free() })

	load := func() {
		o := stubOptions("ok", map[string]string{"DS4_STUB_LOG": log})
		// A name ds4-server reads as "no thinking" must not reach it.
		o.Model = "deepseek-chat"
		Expect(b.Load(o)).To(Succeed())
	}
	stream := func(o *pb.PredictOptions, ctx ...context.Context) ([]*pb.Reply, error) {
		c := context.Background()
		if len(ctx) > 0 {
			c = ctx[0]
		}
		out := make(chan *pb.Reply, 64)
		err := b.PredictStreamRichContext(c, o, out)
		close(out)
		var replies []*pb.Reply
		for r := range out {
			replies = append(replies, r)
		}
		return replies, err
	}

	It("answers a chat with content and reasoning, and maps usage", func() {
		load()
		r, err := b.PredictRichContext(context.Background(), chatOpts(user("hi")))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal("Hello there."))
		Expect(r.ChatDeltas).To(HaveLen(1))
		Expect(r.ChatDeltas[0].Content).To(Equal("Hello there."))
		Expect(r.ChatDeltas[0].ReasoningContent).To(Equal("The user greets me."))
		Expect(r.PromptTokens).To(BeEquivalentTo(12))
		Expect(r.Tokens).To(BeEquivalentTo(5))

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("auth \n"), "ds4-server takes no API key")
		bodies := loggedBodies(log)
		Expect(bodies).To(HaveLen(1))
		Expect(bodies[0]).To(HaveKeyWithValue("model", "ds4"))
	})

	It("returns tool calls and reasoning as ChatDeltas, streamed and not, with nothing of the call in the content", func() {
		load()
		o := chatOpts(user("Weather in Paris?"))
		o.Tools = weatherTool

		r, err := b.PredictRichContext(context.Background(), o)
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Message).To(BeEmpty())
		Expect(r.ChatDeltas[0].Content).To(BeEmpty())
		Expect(r.ChatDeltas[0].ReasoningContent).To(Equal("I need the weather."))
		Expect(r.ChatDeltas[0].ToolCalls).To(HaveLen(1))
		tc := r.ChatDeltas[0].ToolCalls[0]
		Expect(tc.Id).To(Equal("call_1"))
		Expect(tc.Name).To(Equal("get_weather"))
		Expect(tc.Arguments).To(Equal(`{"city":"Paris"}`))

		replies, err := stream(o)
		Expect(err).ToNot(HaveOccurred())
		var name, args, reasoning string
		for _, rep := range replies {
			Expect(rep.Message).To(BeEmpty(), "a tool call must not stream as content")
			for _, d := range rep.ChatDeltas {
				Expect(d.Content).To(BeEmpty())
				reasoning += d.ReasoningContent
				for _, c := range d.ToolCalls {
					name += c.Name
					args += c.Arguments
				}
			}
		}
		Expect(reasoning).To(Equal("Thinking."))
		Expect(name).To(Equal("get_weather"))
		Expect(args).To(Equal(`{"city":"Paris"}`))
		Expect(replies[len(replies)-1].Tokens).To(BeEquivalentTo(3))
	})

	It("streams content and reasoning apart, and plain completions", func() {
		load()
		replies, err := stream(chatOpts(user("hi")))
		Expect(err).ToNot(HaveOccurred())
		var content, reasoning string
		for _, rep := range replies {
			for _, d := range rep.ChatDeltas {
				content += d.Content
				reasoning += d.ReasoningContent
			}
		}
		Expect(content).To(Equal("Hello there."))
		Expect(reasoning).To(Equal("Thinking."))

		results := make(chan string, 8)
		Expect(b.PredictStream(&pb.PredictOptions{Prompt: "The capital of France is"}, results)).To(Succeed())
		var text string
		for s := range results {
			text += s
		}
		Expect(text).To(Equal(" Paris."))
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "The capital of France is"})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal(" Paris."))
	})

	It("fails a stream that ends before [DONE]", func() {
		load()
		_, err := stream(chatOpts(user("no done")))
		Expect(err).To(MatchError(ContainSubstring("ds4: the stream of ds4-server ended before it was complete")))
	})

	It("closes the HTTP request when the caller cancels", func() {
		load()
		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan *pb.Reply, 64)
		errc := make(chan error, 1)
		go func() { errc <- b.PredictStreamRichContext(ctx, chatOpts(user("slow")), out) }()
		Eventually(out, 5*time.Second).Should(Receive())
		Expect(b.Busy()).To(BeTrue())
		cancel()
		Eventually(errc, 5*time.Second).Should(Receive(MatchError(context.Canceled)))
		Eventually(func() string { s, _ := os.ReadFile(log); return string(s) }, 5*time.Second).Should(ContainSubstring("disconnected"))
		Expect(b.Busy()).To(BeFalse())
	})

	It("reports a ds4-server that dies under a request with its last output, and starts it again for the next one", func() {
		load()
		first := b.sc.Pid()
		_, err := stream(chatOpts(user("die")))
		Expect(err).To(MatchError(And(ContainSubstring("ds4: the request failed because ds4-server exited"), ContainSubstring("CUDA error: out of memory"))))

		r, err := b.PredictRichContext(context.Background(), chatOpts(user("hi again")))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal("Hello there."))
		Expect(b.sc.Pid()).ToNot(Equal(first))
	})

	Context("with the workers of a distributed model", func() {
		loadCoordinator := func(env map[string]string, options ...string) {
			env["DS4_STUB_LOG"] = log
			o := stubOptions("ok", env, append([]string{"ds4_role:coordinator", "ds4_layers:0:19", "ds4_listen:127.0.0.1:9911"}, options...)...)
			Expect(b.Load(o)).To(Succeed())
		}
		refusals := func() int {
			s, _ := os.ReadFile(log)
			return strings.Count(string(s), "route incomplete\n")
		}
		content := func(replies []*pb.Reply) string {
			var s string
			for _, rep := range replies {
				for _, d := range rep.ChatDeltas {
					s += d.Content
				}
			}
			return s
		}

		It("sends a request again until the route forms, refused with an HTTP error or a stream's error event", func() {
			loadCoordinator(map[string]string{"DS4_STUB_ROUTE": "500ms"})
			r, err := b.PredictRichContext(context.Background(), chatOpts(user("hi")))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(r.Message)).To(Equal("Hello there."))
			Expect(refusals()).To(BeNumerically(">=", 2))

			Expect(b.Free()).To(Succeed())
			Expect(os.Remove(log)).To(Succeed())
			loadCoordinator(map[string]string{"DS4_STUB_ROUTE": "500ms"})
			replies, err := stream(chatOpts(user("hi")))
			Expect(err).ToNot(HaveOccurred())
			Expect(content(replies)).To(Equal("Hello there."))
			Expect(refusals()).To(BeNumerically(">=", 2))

			Expect(b.Free()).To(Succeed())
			Expect(os.Remove(log)).To(Succeed())
			loadCoordinator(map[string]string{"DS4_STUB_ROUTE": "500ms", "DS4_STUB_ROUTE_SSE": "1"})
			replies, err = stream(chatOpts(user("hi")))
			Expect(err).ToNot(HaveOccurred())
			Expect(content(replies)).To(Equal("Hello there."))
			Expect(refusals()).To(BeNumerically(">=", 2))
		})

		It("fails with UNAVAILABLE and ds4-server's error once ds4_route_timeout has passed", func() {
			loadCoordinator(map[string]string{"DS4_STUB_ROUTE": "1h"}, "ds4_route_timeout:1")
			start := time.Now()
			_, err := b.PredictRichContext(context.Background(), chatOpts(user("hi")))
			Expect(status.Code(err)).To(Equal(codes.Unavailable), "got %v", err)
			Expect(err).To(MatchError(ContainSubstring("ds4: ds4-server answered 500: distributed route incomplete: missing layer 20")))
			Expect(time.Since(start)).To(And(BeNumerically(">=", time.Second), BeNumerically("<", 5*time.Second)))
			Expect(refusals()).To(BeNumerically(">=", 3))
			Expect(b.Busy()).To(BeFalse())
		})

		It("stops waiting when the caller cancels", func() {
			loadCoordinator(map[string]string{"DS4_STUB_ROUTE": "1h"})
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(300*time.Millisecond, cancel)
			start := time.Now()
			_, err := stream(chatOpts(user("hi")), ctx)
			Expect(err).To(MatchError(context.Canceled))
			Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
			Expect(b.Busy()).To(BeFalse())
		})

		It("does not send again a request that has streamed output", func() {
			loadCoordinator(map[string]string{})
			replies, err := stream(chatOpts(user("route lost")))
			Expect(err).To(MatchError("ds4: ds4-server failed while streaming: distributed route incomplete: missing layer 20"))
			Expect(content(replies)).To(Equal("Hel"))
			Expect(loggedBodies(log)).To(HaveLen(1))
		})
	})

	It("does not send a request again for a model that is not distributed", func() {
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_LOG": log, "DS4_STUB_ROUTE": "1h"}))).To(Succeed())
		_, err := b.PredictRichContext(context.Background(), chatOpts(user("hi")))
		Expect(err).To(MatchError("ds4: ds4-server answered 500: distributed route incomplete: missing layer 20"))
		Expect(loggedBodies(log)).To(HaveLen(1))
	})

	It("refuses a prediction without a loaded model", func() {
		_, err := b.PredictRichContext(context.Background(), chatOpts(user("hi")))
		Expect(grpcerrors.IsModelNotLoaded(err)).To(BeTrue(), "got %v", err)
	})
})
